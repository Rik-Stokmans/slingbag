#!/usr/bin/env bash
# Installeert of werkt de slingbag-software bij op de Raspberry Pi 3B.
# Wordt uitgevoerd door install.sh (release) of deploy.sh (vanaf een computer); kan ook handmatig: bash ~/slingbag/deploy/install-pi.sh
set -euo pipefail

APP_DIR="$HOME/slingbag"
DATA_DIR="$HOME/slingbag-data"
SERVICE_USER="$(id -un)"
HOTSPOT_SSID="${HOTSPOT_SSID:-Slingbag}"
HOTSPOT_PSK="${HOTSPOT_PSK:-slingbag-demo}"

step() { printf '\n==> %s\n' "$*"; }

step "Systeempakketten installeren"
sudo apt-get update -qq
sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -qq \
  python3-flask python3-waitress python3-gpiozero alsa-utils ffmpeg avahi-daemon curl
# GPIO-backend voor gpiozero; staat in de Raspberry Pi OS-repository.
sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -qq python3-lgpio \
  || sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -qq python3-rpi-lgpio \
  || echo "LET OP: geen lgpio gevonden; gpiozero probeert een andere GPIO-backend."

step "Spraakengine Piper en stemmen"
if [ "$(uname -m)" != "aarch64" ]; then
  echo "LET OP: dit is geen 64-bit Raspberry Pi OS; Piper werkt dan niet. Alleen eigen opnames zijn bruikbaar."
else
  bash "$APP_DIR/deploy/download-vendor.sh"
  rm -rf "$APP_DIR/vendor/piper"
  tar -xzf "$APP_DIR/vendor/piper_linux_aarch64.tar.gz" -C "$APP_DIR/vendor"
  echo "Hallo" | "$APP_DIR/vendor/piper/piper" --model "$APP_DIR/vendor/voices/nl_NL-pim-medium.onnx" \
    --output_file /tmp/slingbag-test.wav >/dev/null 2>&1 && echo "Piper werkt." || echo "LET OP: Piper-test mislukt."
fi

step "Rechten voor GPIO en audio"
sudo usermod -aG gpio,audio "$SERVICE_USER"
# De service mag alleen afsluiten en de klok gelijkzetten zonder wachtwoord.
echo "$SERVICE_USER ALL=(root) NOPASSWD: /usr/bin/systemctl poweroff, /usr/bin/date" | sudo tee /etc/sudoers.d/slingbag >/dev/null
sudo chmod 440 /etc/sudoers.d/slingbag

step "Audio naar de 3,5mm-uitgang"
CONFIG_TXT=/boot/firmware/config.txt
[ -f "$CONFIG_TXT" ] || CONFIG_TXT=/boot/config.txt
grep -q '^dtparam=audio=on' "$CONFIG_TXT" || echo 'dtparam=audio=on' | sudo tee -a "$CONFIG_TXT" >/dev/null
amixer -q -c Headphones sset PCM 70% unmute 2>/dev/null || echo "Koptelefoonuitgang nog niet zichtbaar; na een herstart opnieuw proberen."

step "Hulpknop: USB-microfoon en OpenRouter-sleutel"
MIC_CARD=$(arecord -l 2>/dev/null | sed -n 's/^card [0-9]*: \([^ ]*\) .*/\1/p' | head -1)
if [ -n "$MIC_CARD" ]; then
  echo "Microfoon gevonden: $MIC_CARD"
  # Opnameniveau omhoog; de naam van de regelaar verschilt per microfoon.
  for control in Mic Capture "Mic Capture"; do
    amixer -q -c "$MIC_CARD" sset "$control" 80% cap 2>/dev/null && break
  done
else
  echo "LET OP: geen microfoon gevonden. Sluit de USB-microfoon aan; de hulpknop luistert pas daarna."
fi
mkdir -p "$DATA_DIR/geheim"
chmod 700 "$DATA_DIR/geheim"
if [ -n "${SLINGBAG_OPENROUTER_KEY:-}" ]; then
  # Sleutel alleen in een eigen bestand op de Pi, niet in config.json en niet in de repository.
  ( umask 077; printf '%s\n' "$SLINGBAG_OPENROUTER_KEY" > "$DATA_DIR/geheim/openrouter.key" )
  echo "OpenRouter-sleutel opgeslagen."
elif [ ! -s "$DATA_DIR/geheim/openrouter.key" ]; then
  echo "Nog geen OpenRouter-sleutel: stel hem in via de app (tab Hulpknop)."
fi

step "Cloudflare Access-servicetoken (optioneel)"
# Nodig voor de cloud op https://slingbag.rikstokmans.com (staat achter Cloudflare Access). Alleen in een
# bestand voor de dienst op de Pi, nooit in de repository. Zie docs/cloudflare-access.md.
if [ -n "${SLINGBAG_CF_ACCESS_CLIENT_ID:-}" ] && [ -n "${SLINGBAG_CF_ACCESS_CLIENT_SECRET:-}" ]; then
  bash "$APP_DIR/deploy/pi-cloud-toegang.sh" || echo "LET OP: servicetoken niet opgeslagen."
elif [ -f /etc/slingbag/cloud-toegang.json ]; then
  echo "Servicetoken staat al in /etc/slingbag/cloud-toegang.json."
else
  echo "Geen servicetoken ingesteld (SLINGBAG_CF_ACCESS_CLIENT_ID en SLINGBAG_CF_ACCESS_CLIENT_SECRET)."
fi

step "Bluetooth voor een draadloze speaker"
# BlueZ voor koppelen, bluez-alsa voor geluid via ALSA (apparaat 'bluealsa'). Pakketnamen per pakket,
# zodat één ontbrekend pakket de rest niet tegenhoudt.
for pkg in bluez bluez-alsa-utils libasound2-plugin-bluez; do
  sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -qq "$pkg" \
    || echo "LET OP: pakket $pkg niet gevonden; bluetoothgeluid werkt dan mogelijk niet."
done
sudo usermod -aG bluetooth "$SERVICE_USER" 2>/dev/null || true
sudo rfkill unblock bluetooth || true
sudo systemctl enable --now bluetooth >/dev/null 2>&1 || true
for unit in bluealsa bluealsad; do
  if systemctl list-unit-files "$unit.service" 2>/dev/null | grep -q "^$unit.service"; then
    sudo systemctl enable --now "$unit.service" >/dev/null 2>&1 || true
  fi
done
if command -v wireplumber >/dev/null || command -v pulseaudio >/dev/null; then
  echo "LET OP: PipeWire of PulseAudio gevonden (desktopversie). Gebruik Raspberry Pi OS Lite voor bluetoothgeluid."
fi
bluetoothctl power on >/dev/null 2>&1 || true

step "Cloudkoppeling (optioneel): snelle handtekeningen, live-verbinding en Bluetooth-doorgeven"
# Zonder deze pakketten werkt de slingbag ook: Ed25519 valt terug op een eigen implementatie in Python
# (trager), zonder websockets komen instellingen elke 15 minuten binnen en zonder bless staat
# doorgeven via de telefoon (Bluetooth) uit. Zie README.md, versie 0.6.0.
sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -qq python3-cryptography \
  || echo "LET OP: python3-cryptography niet gevonden; handtekeningen gaan via de (tragere) Python-versie."
# De synchrone client van websockets bestaat vanaf versie 11 (Raspberry Pi OS op basis van Debian 13).
sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -qq python3-websockets \
  || echo "LET OP: python3-websockets niet gevonden; geen live-verbinding met de cloud."
if ! python3 -c "import websockets.sync.client" 2>/dev/null; then
  pip3 install --user --break-system-packages --quiet "websockets>=11" \
    || echo "LET OP: websockets 11 of nieuwer niet geïnstalleerd; geen live-verbinding met de cloud."
fi
# bless (GATT-server via BlueZ en D-Bus) staat niet in apt.
if ! python3 -c "import bless" 2>/dev/null; then
  pip3 install --user --break-system-packages --quiet "bless>=0.2.6" \
    || echo "LET OP: bless niet geïnstalleerd; doorgeven via de telefoon (Bluetooth) staat uit."
fi
# Wifi instellen vanuit de koppelmodus (Bluetooth of de pagina /koppelen) via NetworkManager, zonder sudo:
# alleen de dienstgebruiker mag netwerkverbindingen beheren.
if [ -d /etc/polkit-1/rules.d ]; then
  sudo tee /etc/polkit-1/rules.d/50-slingbag-wifi.rules >/dev/null <<POLKIT
polkit.addRule(function(action, subject) {
  if (subject.user == "$SERVICE_USER" &&
      (action.id == "org.freedesktop.NetworkManager.settings.modify.system" ||
       action.id == "org.freedesktop.NetworkManager.network-control" ||
       action.id == "org.freedesktop.NetworkManager.wifi.scan")) {
    return polkit.Result.YES;
  }
});
POLKIT
fi

step "Wifi: eigen netwerk '$HOTSPOT_SSID' als terugvaloptie"
sudo raspi-config nonint do_wifi_country NL || true
sudo rfkill unblock wifi || true
if command -v nmcli >/dev/null; then
  if ! nmcli -t -f NAME connection show | grep -qx slingbag-hotspot; then
    sudo nmcli connection add type wifi ifname wlan0 con-name slingbag-hotspot ssid "$HOTSPOT_SSID" \
      802-11-wireless.mode ap 802-11-wireless.band bg ipv4.method shared \
      wifi-sec.key-mgmt wpa-psk wifi-sec.psk "$HOTSPOT_PSK" \
      connection.autoconnect yes connection.autoconnect-priority -10 >/dev/null
    echo "Hotspot aangemaakt (alleen actief als geen bekend wifinetwerk in de buurt is)."
  fi
fi

step "Service installeren"
mkdir -p "$DATA_DIR"
sudo tee /etc/systemd/system/slingbag.service >/dev/null <<UNIT
[Unit]
Description=Slingbag-activiteitenhulp
After=network.target sound.target

[Service]
User=$SERVICE_USER
WorkingDirectory=$APP_DIR
ExecStart=/usr/bin/python3 -m slingbag --data $DATA_DIR --poort 80
AmbientCapabilities=CAP_NET_BIND_SERVICE
Restart=on-failure
RestartSec=3

[Install]
WantedBy=multi-user.target
UNIT
sudo systemctl daemon-reload
sudo systemctl enable slingbag.service >/dev/null
sudo systemctl restart slingbag.service

step "Controle"
for _ in $(seq 1 20); do
  if curl -sf http://127.0.0.1/api/status >/dev/null; then
    echo "De slingbag draait: open http://$(hostname).local op je telefoon."
    exit 0
  fi
  sleep 1
done
echo "De service reageert nog niet. Bekijk: journalctl -u slingbag -n 50"
exit 1
