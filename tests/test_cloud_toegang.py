"""Cloudflare Access: servicetoken op de Pi, doorsturen van de headers en herkennen van een Access-weigering."""

import json
import os

import pytest

from slingbag.cloud.client import AccessBlocked, CloudClient, DeviceRevoked, HttpResponse
from slingbag.cloud.identity import RELEASE_KEYS, DeviceIdentity, TrustStore
from slingbag.cloud.toegang import load_access_headers

CLIENT_ID = "abcdef123456.access"
SECRET = "s" * 40


def write(path, data, mode=0o600):
    path.write_text(json.dumps(data) if not isinstance(data, str) else data)
    path.chmod(mode)
    return path


def test_release_vertrouwt_productiecloud():
    trust = TrustStore(release_path=RELEASE_KEYS)
    assert "https://slingbag.rikstokmans.com" in trust.api_bases
    assert trust.keys(), "de releaselijst moet de productiesleutel bevatten"
    assert all(len(raw) == 32 for raw in trust.keys().values())


def test_toegang_bestand_geladen(tmp_path):
    f = write(tmp_path / "t.json", {"client_id": CLIENT_ID, "client_secret": SECRET})
    assert load_access_headers(f) == {"CF-Access-Client-Id": CLIENT_ID, "CF-Access-Client-Secret": SECRET}


def test_toegang_ontbreekt_of_onveilig(tmp_path):
    assert load_access_headers(None) == {}
    assert load_access_headers(tmp_path / "nergens.json") == {}
    open_mode = write(tmp_path / "a.json", {"client_id": CLIENT_ID, "client_secret": SECRET}, 0o644)
    assert load_access_headers(open_mode) == {}
    link = tmp_path / "link.json"
    good = write(tmp_path / "g.json", {"client_id": CLIENT_ID, "client_secret": SECRET})
    os.symlink(good, link)
    assert load_access_headers(link) == {}
    assert load_access_headers(write(tmp_path / "k.json", "geen json")) == {}
    assert load_access_headers(write(tmp_path / "l.json", {"client_id": "x\r\nEvil: 1", "client_secret": SECRET})) == {}
    assert load_access_headers(write(tmp_path / "m.json", {"client_id": CLIENT_ID})) == {}


class Recorder:
    def __init__(self, response):
        self.response, self.calls = response, []

    def request(self, method, url, body=None, headers=None, timeout=20, stream=False):
        self.calls.append((url, dict(headers or {})))
        return self.response


def client(tmp_path, response, access=True):
    return CloudClient(DeviceIdentity(tmp_path / "id.key"), TrustStore(release_path=RELEASE_KEYS), lambda: None,
                       transport=Recorder(response),
                       access={"CF-Access-Client-Id": CLIENT_ID, "CF-Access-Client-Secret": SECRET} if access else None)


def test_headers_alleen_over_https(tmp_path):
    ok = HttpResponse(200, {"content-type": "application/json"}, b"{}")
    c = client(tmp_path, ok)
    c._send("https://slingbag.rikstokmans.com", "GET", "/v1/cloud-keys")
    c._send("http://127.0.0.1:8080", "GET", "/v1/cloud-keys")
    https_headers, http_headers = (call[1] for call in c.transport.calls)
    assert https_headers["CF-Access-Client-Id"] == CLIENT_ID and https_headers["CF-Access-Client-Secret"] == SECRET
    assert "CF-Access-Client-Id" not in http_headers and "CF-Access-Client-Secret" not in http_headers
    plain = client(tmp_path, ok, access=False)
    plain._send("https://slingbag.rikstokmans.com", "GET", "/x")
    assert "CF-Access-Client-Id" not in plain.transport.calls[0][1]
    assert c.access_headers("https://x") and not c.access_headers("http://x")


@pytest.mark.parametrize("resp", [
    HttpResponse(302, {"location": "https://x.cloudflareaccess.com/cdn-cgi/access/login/h"}, b""),
    HttpResponse(403, {"content-type": "text/html; charset=utf-8"}, b"<html>Forbidden</html>"),
    HttpResponse(401, {"content-type": "text/html"}, b"<html></html>"),
])
def test_access_weigering_herkend(tmp_path, resp):
    with pytest.raises(AccessBlocked) as err:
        client(tmp_path, resp)._send("https://slingbag.rikstokmans.com", "POST", "/v1/pairing/claim", {})
    assert "cloud-toegang.json" in str(err.value)
    assert SECRET not in str(err.value)


def test_json_403_blijft_apparaat_ingetrokken(tmp_path):
    resp = HttpResponse(403, {"content-type": "application/json"}, b'{"error":{"code":"revoked","message":"weg"}}')
    c = client(tmp_path, resp)
    got = c._send("https://slingbag.rikstokmans.com", "GET", "/v1/device/settings")
    with pytest.raises(DeviceRevoked):
        c._raise_for(got, "Test")
