"""Knoppen- en lampadapter: koppelt de GPIO-pinnen van de Pi aan de software (TR-04).

Aansluiting (BCM-nummers, fysieke pin tussen haakjes):
    groen GPIO17 (11) · geel GPIO27 (13) · blauw GPIO22 (15) · rood GPIO23 (16)
    statuslampje GPIO24 (18) via 330 Ω · GND (9, 14, 20 of 6)
Elke knop zit tussen zijn GPIO-pin en GND; de interne pull-up houdt de pin hoog
tot de knop wordt ingedrukt. Er is dus geen externe weerstand nodig voor de knoppen.
"""

from __future__ import annotations

import logging
from typing import Callable

log = logging.getLogger(__name__)

BUTTON_PINS = {"groen": 17, "geel": 27, "blauw": 22, "rood": 23}
LED_PIN = 24
SHUTDOWN_HOLD_S = 5  # groen en rood tegelijk vasthouden = veilig afsluiten (voor de begeleider)
# Geel en blauw tegelijk 5 seconden vasthouden = koppelmodus voor setup via de telefoon (zie cloud/sync.py).

# Lamppatronen per toestand: (aan-tijd, uit-tijd) in seconden; None = continu.
LIGHT_PATTERNS = {
    "uit": None,
    "aan": None,
    "knipperen": (0.6, 0.6),   # uitnodiging wacht op een antwoord
    "pulseren": (1.5, 1.5),    # pauze
    "fout": (0.1, 0.1),        # instellingen of audio ontbreken
    "gedimd": None,            # discrete stand: zwak en continu
}
DIMMED_VALUE = 0.08


def lamp_pattern(pattern: str, mode: str) -> str:
    """Past het lamppatroon aan op de stand van het statuslampje (instelling ``lampje``).

    normaal: zoals per toestand bedoeld · discreet: alleen een zwak, vast lampje, zonder knipperen ·
    uit: het lampje blijft altijd uit (de toestand is wel in de app te zien).
    """
    if mode == "uit" or pattern == "uit":
        return "uit"
    if mode == "discreet":
        return "gedimd"
    return pattern


class _Panel:
    """Gemeenschappelijk: onthoudt het gevraagde patroon, zodat een nieuwe stand meteen zichtbaar is."""

    mode = "normaal"
    requested = "uit"
    light = "uit"

    def set_mode(self, mode: str) -> None:
        self.mode = mode
        self.set_light(self.requested)

    def set_light(self, pattern: str) -> None:
        self.requested = pattern
        self._show(lamp_pattern(pattern, self.mode))

    def _show(self, pattern: str) -> None:
        self.light = pattern


class SimulatedPanel(_Panel):
    """Zonder GPIO (bijvoorbeeld op de Mac) komen knopdrukken uit het testpaneel in de app."""

    simulated = True

    def __init__(self, on_press: Callable[[str], None], on_shutdown: Callable[[], None],
                 on_pairing: Callable[[], None] | None = None):
        self.on_press = on_press

    def close(self) -> None:
        pass


class GpioPanel(_Panel):
    simulated = False

    def __init__(self, on_press: Callable[[str], None], on_shutdown: Callable[[], None],
                 on_pairing: Callable[[], None] | None = None):
        from gpiozero import Button, PWMLED

        self.on_press = on_press
        self.on_shutdown = on_shutdown
        self.on_pairing = on_pairing
        self.buttons = {}
        for name, pin in BUTTON_PINS.items():
            # bounce_time vangt contactdender af; de interactielogica heeft daarnaast een korte vergrendeling.
            button = Button(pin, pull_up=True, bounce_time=0.05, hold_time=SHUTDOWN_HOLD_S)
            button.when_pressed = lambda _b=None, n=name: self.on_press(n)
            button.when_held = self._held
            self.buttons[name] = button
        self.led = PWMLED(LED_PIN)

    def _held(self) -> None:
        if self.buttons["groen"].is_held and self.buttons["rood"].is_held:
            log.info("Groen en rood vastgehouden: afsluiten")
            self.on_shutdown()
        elif self.on_pairing and self.buttons["geel"].is_held and self.buttons["blauw"].is_held:
            log.info("Geel en blauw vastgehouden: koppelmodus")
            self.on_pairing()

    def _show(self, pattern: str) -> None:
        if pattern == self.light:
            return
        self.light = pattern
        if pattern == "uit":
            self.led.off()
        elif pattern == "aan":
            self.led.value = 0.6
        elif pattern == "gedimd":
            self.led.value = DIMMED_VALUE
        elif pattern == "pulseren":
            on, off = LIGHT_PATTERNS[pattern]
            self.led.pulse(fade_in_time=on, fade_out_time=off)
        else:
            on, off = LIGHT_PATTERNS[pattern]
            self.led.blink(on_time=on, off_time=off)

    def close(self) -> None:
        self.led.off()
        for button in self.buttons.values():
            button.close()
        self.led.close()


def create_panel(on_press, on_shutdown, simulate: bool, on_pairing=None):
    if simulate:
        return SimulatedPanel(on_press, on_shutdown, on_pairing)
    try:
        return GpioPanel(on_press, on_shutdown, on_pairing)
    except Exception as exc:  # gpiozero ontbreekt of er is geen GPIO-chip
        log.warning("GPIO niet beschikbaar (%s); val terug op het testpaneel.", exc)
        return SimulatedPanel(on_press, on_shutdown, on_pairing)
