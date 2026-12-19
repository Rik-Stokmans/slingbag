"""Start de slingbag-service: ``python3 -m slingbag [--simulatie]``."""

from __future__ import annotations

import argparse
import logging
import os
import signal
import sys
from pathlib import Path

from .api import create_app
from .cloud.toegang import DEFAULT_PATH as DEFAULT_ACCESS_FILE
from .service import SlingbagService

ROOT = Path(__file__).resolve().parent.parent


def parse_args(argv: list[str] | None = None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(description="Slingbag-activiteitenhulp")
    parser.add_argument("--data", type=Path, default=Path.home() / "slingbag-data",
                        help="map voor instellingen, opnames, spraak en logboek")
    parser.add_argument("--stemmen", type=Path, default=ROOT / "vendor" / "voices")
    parser.add_argument("--piper", type=Path, default=ROOT / "vendor" / "piper" / "piper")
    parser.add_argument("--host", default="0.0.0.0")
    parser.add_argument("--poort", type=int, default=8080)
    parser.add_argument("--audio-apparaat", default="plughw:CARD=Headphones,DEV=0")
    parser.add_argument("--microfoon", default="auto",
                        help="ALSA-apparaat voor de hulpknop, 'auto' (eerste opname-ingang) of 'geen'")
    parser.add_argument("--simulatie", action="store_true",
                        help="zonder GPIO: knoppen via het testpaneel in de app")
    parser.add_argument("--cloud-ontwikkelen", action="store_true",
                        default=os.environ.get("SLINGBAG_CLOUD_ONTWIKKELEN") == "1",
                        help="ook koppelen met het cloudadres uit de instellingen (alleen voor een eigen "
                             "ontwikkelomgeving; de lokale app kan dit niet aanzetten)")
    parser.add_argument("--cloud-ontwikkelsleutels", type=Path, default=None, metavar="PAD",
                        help="extra vertrouwde cloudsleutels (en API-adressen) uit dit JSON-bestand, alleen voor "
                             "een eigen ontwikkelomgeving. Het bestand moet van root of van de dienst zijn en "
                             "chmod 600 hebben; anders wordt het genegeerd. Er is bewust geen omgevingsvariabele "
                             "of instelling voor.")
    parser.add_argument("--cloud-toegang", type=Path, default=DEFAULT_ACCESS_FILE, metavar="PAD",
                        help="JSON-bestand met het Cloudflare Access-servicetoken (client_id en client_secret) "
                             "voor de cloud achter Cloudflare Access. Alleen gebruikt als het bestaat, van root of "
                             "de dienst is en chmod 600 heeft. Standaard %(default)s.")
    return parser.parse_args(argv)


def main() -> None:
    args = parse_args()
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(name)s: %(message)s")
    service = SlingbagService(args.data, args.stemmen, args.piper, simulate=args.simulatie,
                              audio_device=args.audio_apparaat, microphone=args.microfoon,
                              cloud_options={"developer": args.cloud_ontwikkelen,
                                             "developer_keys": args.cloud_ontwikkelsleutels,
                                             "access_file": args.cloud_toegang})
    service.start()
    signal.signal(signal.SIGTERM, lambda *_: (service.close(), sys.exit(0)))

    app = create_app(service)
    try:
        from waitress import serve
        serve(app, host=args.host, port=args.poort, threads=6)
    except ImportError:
        app.run(host=args.host, port=args.poort, threaded=True)
    finally:
        service.close()


if __name__ == "__main__":
    main()
