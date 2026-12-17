"""Servicetoken voor Cloudflare Access (niet-interactieve toegang van de slingbag tot de cloud).

De cloud op https://slingbag.rikstokmans.com staat achter Cloudflare Access. Een slingbag kan niet
inloggen via een browser; daarom stuurt hij een Access-servicetoken mee (``CF-Access-Client-Id`` en
``CF-Access-Client-Secret``). Het token staat alleen op de Pi, in een bestand dat alleen de dienst
(of root) kan lezen, nooit in de repository, in config.json of in een instellingenpakket:

    /etc/slingbag/cloud-toegang.json   {"client_id": "….access", "client_secret": "…"}

Het bestand moet een gewoon bestand zijn (geen symbolische link), van root of van de dienstgebruiker,
met ``chmod 600``; anders wordt het genegeerd. Het token gaat alleen mee over ``https://``. Het
geeft alleen toegang tot de apparaat-routes die in Cloudflare voor dit token zijn opengezet; de cloud
beveiligt die zelf nog met koppelcodes en apparaattokens.
"""

from __future__ import annotations

import json
import logging
import os
import re
import stat
from pathlib import Path

log = logging.getLogger(__name__)

DEFAULT_PATH = Path("/etc/slingbag/cloud-toegang.json")
_ID = re.compile(r"^[A-Za-z0-9._-]{8,200}$")
_SECRET = re.compile(r"^[A-Za-z0-9._-]{16,200}$")


def load_access_headers(path: Path | None) -> dict:
    """Geeft de Access-headers uit het bestand, of ``{}`` als het ontbreekt of niet veilig/geldig is."""
    if not path:
        return {}
    path = Path(path)
    try:
        fd = os.open(path, os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0))
    except FileNotFoundError:
        return {}
    except OSError as exc:
        log.error("Cloud-toegang: %s niet te openen (%s).", path, exc.strerror)
        return {}
    try:
        info = os.fstat(fd)
        if not stat.S_ISREG(info.st_mode) or info.st_uid not in (0, os.geteuid()) or info.st_mode & 0o077:
            log.error("Cloud-toegang: %s genegeerd (moet een gewoon bestand zijn van root of de dienst, chmod 600).", path)
            return {}
        with os.fdopen(fd, "r", encoding="utf-8") as handle:
            fd = -1
            data = json.load(handle)
    except (ValueError, OSError):
        log.error("Cloud-toegang: %s is geen geldige JSON.", path)
        return {}
    finally:
        if fd >= 0:
            os.close(fd)
    client_id = data.get("client_id") if isinstance(data, dict) else None
    secret = data.get("client_secret") if isinstance(data, dict) else None
    if not (isinstance(client_id, str) and _ID.match(client_id) and isinstance(secret, str) and _SECRET.match(secret)):
        log.error("Cloud-toegang: %s mist een geldige client_id en client_secret.", path)
        return {}
    log.info("Cloud-toegang: Access-servicetoken geladen uit %s.", path)
    return {"CF-Access-Client-Id": client_id, "CF-Access-Client-Secret": secret}
