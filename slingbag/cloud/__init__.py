"""Koppeling van de slingbag met het cloudplatform (docs/protocol.md).

* ``canonical``: canonieke JSON en de te ondertekenen bytes;
* ``ed25519``: ondertekenen en controleren (``cryptography``, PyNaCl of zuiver Python);
* ``identity``: apparaatsleutel en vertrouwde cloudsleutels;
* ``store``: koppeling, outbox en syncstatus op de microSD-kaart;
* ``protocol``: berichten maken en controleren, zonder netwerk;
* ``client``: HTTPS naar de cloud-API;
* ``sync``: ``CloudSync``, het ene punt voor koppelen, instellingen, gebeurtenissen en opdrachten;
* ``live``: WebSocket voor live-opdrachten en status (optioneel: pakket ``websockets``);
* ``ble``: Bluetooth LE met de telefoon als doorgeefluik (optioneel: pakket ``bless``);
* ``gateway``: hulpknop via de AI-gateway van de cloud.

Alles is optioneel: zonder koppeling werkt de slingbag precies zoals voorheen.
"""
