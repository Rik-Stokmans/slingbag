"""Slingbag-service: verbindt alle componenten en verwerkt gebeurtenissen één voor één.

Knoppen, audio, planner en app plaatsen hun gebeurtenissen in één wachtrij. Een
enkele thread voert ze uit op de interactiecontroller, zodat twee gelijktijdige
gebeurtenissen nooit tegelijk de toestand veranderen.
"""

from __future__ import annotations

import logging
import os
import queue
import shutil
import subprocess
import threading
import time
from concurrent.futures import Future
from pathlib import Path

from . import __version__
from .assistent import HelpAssistant
from .audio import AudioPlayer
from .begeleider import Notifier
from .cloud.gateway import AIRouter, CloudAIClient
from .cloud.sync import CloudSync
from .config import ConfigStore, active_profile
from .geheugen import MemoryStore
from .hardware import create_panel
from . import taal
from .interaction import InteractionController, SystemClock, session_items
from .kosten import CostLog
from .logbook import Logbook
from .microfoon import Microphone
from .openrouter import KeyStore, OpenRouterClient
from . import opvulzinnen
from .scheduler import Planner
from .speech import PiperEngine, SpeechLibrary
from .stem import Voice

log = logging.getLogger(__name__)
TICK_S = 0.25


class SlingbagService:
    def __init__(self, data_dir: Path, voices_dir: Path, piper_binary: Path | None = None,
                 simulate: bool = False, audio_device: str = "plughw:CARD=Headphones,DEV=0",
                 clock=None, microphone: str = "auto", cloud_transport=None, cloud_options: dict | None = None):
        self.data_dir = Path(data_dir)
        self.clock = clock or SystemClock()
        self.events: queue.Queue = queue.Queue()
        self._lock = threading.Lock()
        self._stopping = threading.Event()

        self.config_store = ConfigStore(self.data_dir / "config.json")
        self.logbook = Logbook(self.data_dir / "logboek.csv")
        self.speech = SpeechLibrary(self.data_dir, PiperEngine(voices_dir, piper_binary))
        self.audio = AudioPlayer(device=audio_device)
        self.panel = create_panel(on_press=self.press, on_shutdown=self.shutdown, simulate=simulate,
                                  on_pairing=self.pairing_gesture)
        self.planner = Planner()
        self.controller = InteractionController(
            self.config_store, self.speech, self.audio, self.panel, self.logbook,
            clock=self.clock,
            notify_audio_done=lambda token: self.post(lambda: self.controller.audio_finished(token)),
        )
        # Hulpknop: AI-gesprek met de blauwe knop. Sleutel en herinneringen staan alleen op de Pi.
        help_settings = lambda: self.config_store.get()["hulpknop"]  # noqa: E731
        self.keys = KeyStore(self.data_dir / "geheim" / "openrouter.key",
                             fallback=os.environ.get("OPENROUTER_API_KEY"))
        # Kosten en snelheid per AI-aanroep (alleen getallen, nooit tekst).
        self.costs = CostLog(self.data_dir / "hulp" / "kosten.jsonl", self.clock)
        # Cloudkoppeling (0.6): koppelen, instellingen, outbox, live-opdrachten en bluetooth via de telefoon.
        # Zonder koppeling doet dit niets en werkt de slingbag zoals voorheen.
        self.cloud = CloudSync(self, self.data_dir, lambda: self.config_store.get()["cloud"],
                               transport=cloud_transport, **(cloud_options or {}))
        self.logbook.listeners.append(self.cloud.on_log)
        # Gekoppeld gaat de hulpknop standaard via de AI-gateway van de cloud (instelling); anders, of als de
        # gateway onbereikbaar is en er een eigen sleutel is, rechtstreeks naar OpenRouter.
        self.openrouter = OpenRouterClient(self.keys, help_settings, on_usage=self.costs.record)
        self.ai = AIRouter(
            self.openrouter,
            CloudAIClient(self.cloud.client, lambda: self.cloud.paired() and not self.cloud.revoked(),
                          on_usage=self.costs.record),
            lambda: self.config_store.get()["cloud"]["hulpknop_via_cloud"],
        )
        self.memory = MemoryStore(self.data_dir, self.clock)
        self.voice = Voice(self.ai, self.speech, self.audio, help_settings,
                           lambda: taal.stem(self.config_store.get()), self.data_dir / "cache" / "hulp")
        self.microphone = Microphone(microphone)
        self.notifier = Notifier(help_settings)
        self.assistant = HelpAssistant(
            self.config_store, self.ai, self.voice, self.microphone, self.memory, self.notifier,
            self.panel, self.logbook, self.clock, simulate=simulate,
            on_ended=lambda activity: self.post(lambda: self.controller.help_ended(activity)),
        )
        # Transcriptie naar de cloud: alleen als het pakket van de organisatie dat voor deze cliënt toestaat.
        self.assistant.on_transcript = self.cloud.queue_transcript
        self.controller.assistant = self.assistant
        self._thread = threading.Thread(target=self._run, name="gebeurtenislus", daemon=True)

    # --- levenscyclus ------------------------------------------------------------

    def start(self, cloud: bool = True) -> None:
        self.audio.set_output(self.config_store.get()["speaker"])
        self.audio.set_volume(self.config_store.get()["volume"])
        self.panel.set_mode(self.config_store.get()["lampje"])
        self.prepare_speech()
        self.memory.purge_conversations(self.config_store.get()["hulpknop"]["bewaartermijn_dagen"])
        self.prepare_fillers()
        self.logbook.write(self.clock.now(), "", "opgestart", "rust", detail=f"versie {__version__}")
        self._thread.start()
        if cloud:
            self.start_cloud()

    def start_cloud(self) -> None:
        """Start de syncthread, de WebSocket (als ``websockets`` er is) en bluetooth (als ``bless`` er is)."""
        from .cloud.ble import BleGatt, BlessGattServer, bless_available
        from .cloud.live import LiveChannel

        self.cloud.live = LiveChannel(self.cloud)
        self.cloud.live.start()
        gatt = BleGatt(self.cloud)
        self.cloud.ble = gatt
        ok, reason = bless_available()
        if not self.config_store.get()["cloud"]["bluetooth"]:
            gatt.message = "Bluetooth-doorgeven staat uit (instelling)."
        elif not ok:
            gatt.message = reason
        else:
            BlessGattServer(gatt, self.cloud.identity.ble_name).start()
        self.cloud.start()

    def pairing_gesture(self) -> None:
        """Geel en blauw samen 5 seconden vastgehouden: koppelmodus (10 minuten) voor setup via de telefoon."""
        self.cloud.start_pairing_mode()
        self.post(lambda: self.controller.stop("koppelmodus"))

    def close(self) -> None:
        self._stopping.set()
        self.assistant.stop("afsluiten")
        self.audio.close()
        self.voice.close()
        self.panel.close()
        self.cloud.close()

    def _run(self) -> None:
        while not self._stopping.is_set():
            try:
                job = self.events.get(timeout=TICK_S)
            except queue.Empty:
                job = None
            with self._lock:
                if job is not None:
                    job()
                self.controller.tick()
                for entry in self.planner.due(self.config_store.get()["planning"], self.clock.now()):
                    self.controller.invite(entry["activiteit"], "planning")

    # --- gebeurtenissen ----------------------------------------------------------

    def post(self, job) -> None:
        self.events.put(job)

    def call(self, fn, timeout: float = 60):
        """Voert ``fn`` uit in de gebeurtenislus en wacht op het resultaat (voor de web-API)."""
        future: Future = Future()

        def job():
            try:
                future.set_result(fn())
            except Exception as exc:  # doorgeven aan de aanroeper
                future.set_exception(exc)

        self.post(job)
        return future.result(timeout=timeout)

    def press(self, button: str) -> None:
        self.post(lambda: self.controller.press(button))

    def prepare_speech(self) -> None:
        """Genereert vooraf alle spraak en ruimt verouderde spraakbestanden op.

        Het actieve gebruikersprofiel gaat voor; daarna de andere profielen, zodat wisselen direct werkt.
        """
        config = self.config_store.get()
        voice = taal.stem(config)
        active = active_profile(config)
        profiles = [active, *(p for p in config["profielen"] if p is not active)]
        jobs, keep = [], set()
        for profile in profiles:
            speed = profile.get("spreeksnelheid", 1.0)
            for activity in config["activiteiten"]:
                for item in session_items(config, activity, profile):
                    text = item if isinstance(item, str) else (item.get("tekst") or "")
                    if not text.strip():
                        jobs.append((item, speed))  # alleen een opname
                        continue
                    path = self.speech.cache_path(text, voice, speed)
                    if path not in keep:
                        keep.add(path)
                        jobs.append((item, speed))
        self.speech.cleanup(keep)
        self.speech.prepare_async(jobs, voice)

    def prepare_fillers(self) -> None:
        """Zet de opvulzinnen van de hulpknop op de achtergrond alvast om naar spraak (zoals vaste zinnen)."""
        config = self.config_store.get()
        help_cfg = config["hulpknop"]
        if not help_cfg.get("actief") or not help_cfg.get("opvulzinnen", {}).get("actief"):
            return
        self.voice.prepare(opvulzinnen.all_texts(opvulzinnen.for_config(config)))

    def set_volume_live(self, volume: int) -> int:
        """Volume aanpassen tijdens een sessie: meteen hoorbaar, opgeslagen en vastgelegd in het logboek."""
        volume = max(0, min(100, int(volume)))
        old = self.config_store.get()["volume"]
        self.config_store.update(lambda c: c.update(volume=volume))
        self.audio.set_volume(volume)
        if volume != old:
            self.post(lambda: self.controller.note("volume", f"{old} naar {volume}"))
        return volume

    def set_profile_live(self, profile_id: str) -> None:
        """Wisselt van gebruikersprofiel zonder de overige (nog niet opgeslagen) instellingen te raken."""
        self.config_store.update(lambda c: c.update(profiel=profile_id))
        self.post(lambda: self.controller.note("profiel", profile_id))
        self.prepare_speech()

    def caretaker_reply(self, request_id: str, status: str, message: str | None) -> dict | None:
        """De begeleider reageert in de app; het bericht wordt op de slingbag voorgelezen."""
        item = self.memory.respond(request_id, status, message)
        if item and message:
            def deliver():
                if self.controller.state == "hulpgesprek":
                    self.assistant.caretaker_message(message)
                elif self.controller.state == "rust":
                    name = self.config_store.get()["hulpknop"]["begeleider"].get("naam") or "Je begeleider"
                    self.assistant.announce(f"Bericht van {name}: {message}")
                else:
                    # Midden in een activiteit niet onderbreken; het bericht staat in de app.
                    self.logbook.write(self.clock.now(), "", "bericht_niet_voorgelezen", self.controller.state)
            self.post(deliver)
        return item

    def config_saved(self) -> None:
        self.audio.set_output(self.config_store.get()["speaker"])
        self.audio.set_volume(self.config_store.get()["volume"])
        self.panel.set_mode(self.config_store.get()["lampje"])
        self.prepare_speech()
        self.prepare_fillers()
        self.post(self.controller.clear_error)

    def shutdown(self) -> None:
        self.logbook.write(self.clock.now(), "", "afsluiten", self.controller.state)
        self.audio.stop()
        self.panel.set_light("uit")
        if self.panel.simulated:
            log.info("Afsluiten gevraagd (simulatie: genegeerd)")
            return
        subprocess.Popen(["sudo", "-n", "/usr/bin/systemctl", "poweroff"])

    def set_clock(self, epoch_s: float) -> bool:
        """Zet de systeemklok gelijk met de telefoon als die meer dan een minuut afwijkt (TR-06).

        De Pi 3B heeft geen klokbatterij; zonder internet kan de tijd na het opstarten afwijken.
        """
        if abs(time.time() - epoch_s) < 60:
            return False
        if self.panel.simulated:
            log.info("Klok gelijkzetten gevraagd (simulatie: genegeerd)")
            return False
        result = subprocess.run(["sudo", "-n", "/usr/bin/date", "-s", f"@{int(epoch_s)}"], capture_output=True)
        if result.returncode == 0:
            self.logbook.write(self.clock.now(), "", "klok_gelijkgezet", self.controller.state)
        return result.returncode == 0

    # --- bluetoothspeaker ----------------------------------------------------------------

    def bluetooth_status(self) -> dict:
        speaker = self.config_store.get()["speaker"]
        return {
            "beschikbaar": self.audio.bluetooth.control.available(),
            "soort": speaker["soort"],
            "naam": speaker["naam"],
            "adres": speaker["adres"],
            "verbonden": self.audio.output == "bluetooth" and self.audio.bluetooth.connected,
        }

    def bluetooth_pair(self, address: str, name: str) -> tuple[bool, str]:
        """Koppelt een speaker en zet de uitgang meteen op bluetooth."""
        ok, message = self.audio.bluetooth.control.pair(address)
        if not ok:
            return False, message
        info = self.audio.bluetooth.control.info(address)
        config = self.config_store.get()
        config["speaker"].update({"soort": "bluetooth", "adres": address,
                                  "naam": (info["naam"] or name or address)[:80]})
        self.config_store.save(config)
        self.logbook.write(self.clock.now(), "", "speaker_gekoppeld", self.controller.state,
                           detail=config["speaker"]["naam"])
        self.config_saved()
        self.audio.bluetooth.connected = True  # zojuist verbonden; de bewaking houdt dit daarna bij
        return True, message

    def bluetooth_forget(self, address: str) -> None:
        """Vergeet een apparaat; was het de gekozen speaker, dan terug naar de 3,5mm-uitgang."""
        self.audio.bluetooth.control.remove(address)
        config = self.config_store.get()
        if config["speaker"]["adres"] == address:
            config["speaker"].update({"soort": "aux", "adres": "", "naam": ""})
            self.config_store.save(config)
            self.config_saved()
        self.logbook.write(self.clock.now(), "", "bluetooth_vergeten", self.controller.state, detail=address)

    # --- status ----------------------------------------------------------------------

    def status(self) -> dict:
        with self._lock:
            snapshot = self.controller.snapshot()
        config = self.config_store.get()
        now = self.clock.now()
        upcoming = Planner.next_moment(config["planning"], now)
        snapshot.update({
            "versie": __version__,
            "tijd": now.isoformat(timespec="seconds"),
            "volgende": {"tijd": upcoming[0].isoformat(timespec="minutes"),
                         "activiteit": upcoming[1]["activiteit"]} if upcoming else None,
            "voorbereiding": self.speech.progress(),
            "spraakengine": self.speech.engine.available(),
            "simulatie": self.panel.simulated,
            "speaker": {"soort": self.audio.output, "naam": config["speaker"]["naam"],
                        "verbonden": self.audio.bluetooth.connected},
            "waarschuwingen": self._warnings(),
        })
        return snapshot

    def _warnings(self) -> list[str]:
        warnings = []
        if not self.speech.engine.available():
            warnings.append("De spraakengine of stem ontbreekt; alleen eigen opnames werken.")
        if self.audio.output == "bluetooth" and not self.audio.bluetooth.connected:
            name = self.config_store.get()["speaker"]["naam"] or "De bluetoothspeaker"
            warnings.append(f"{name} is niet verbonden. Zet de speaker aan; de slingbag maakt zelf "
                            "weer verbinding (binnen een halve minuut).")
        if self.config_store.get()["hulpknop"]["actief"]:
            if not self.ai.available():
                warnings.append("Hulpknop: koppel de slingbag met de cloud of stel een eigen OpenRouter-sleutel in "
                                "(tab Hulpknop).")
            if not self.panel.simulated and not self.microphone.available():
                warnings.append("Hulpknop: geen microfoon gevonden. Sluit de USB-microfoon aan.")
        if shutil.which("vcgencmd"):
            try:
                out = subprocess.run(["vcgencmd", "get_throttled"], capture_output=True,
                                     text=True, timeout=2).stdout
                flags = int(out.strip().split("=")[1], 16)
                if flags & 0x1:
                    warnings.append("Te lage voedingsspanning: gebruik een voeding of powerbank van minstens 2,5 A.")
                elif flags & 0x10000:
                    warnings.append("Sinds het opstarten is de voedingsspanning te laag geweest.")
            except (OSError, ValueError, IndexError, subprocess.TimeoutExpired):
                pass
        return warnings
