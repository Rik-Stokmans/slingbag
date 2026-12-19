"""Ed25519 ondertekenen en controleren, met de snelste beschikbare implementatie.

Volgorde:

1. ``cryptography`` (op de Pi: ``sudo apt install python3-cryptography``), snel en constant-time;
2. PyNaCl (``python3-nacl``);
3. een eigen implementatie in zuiver Python volgens RFC 8032, paragraaf 6. Die werkt overal
   zonder extra pakketten en is getest tegen de testvectoren, maar is trager (op een Pi 3B
   ongeveer een tiende seconde per handtekening) en niet constant-time. Voor een apparaat waar
   alleen de eigen dienst draait is dat aanvaardbaar; installeer bij voorkeur ``python3-cryptography``.

Alle functies werken met ruwe bytes: een seed (privésleutel) en publieke sleutel van 32 bytes en
een handtekening van 64 bytes.
"""

from __future__ import annotations

import hashlib
import os

BACKEND = "python"

try:  # pragma: no cover - afhankelijk van wat er geïnstalleerd is
    from cryptography.exceptions import InvalidSignature as _CryptoInvalid
    from cryptography.hazmat.primitives.asymmetric.ed25519 import (
        Ed25519PrivateKey as _CryptoPriv, Ed25519PublicKey as _CryptoPub)
    from cryptography.hazmat.primitives import serialization as _crypto_ser

    BACKEND = "cryptography"
except ImportError:  # pragma: no cover
    try:
        import nacl.exceptions as _nacl_exc
        import nacl.signing as _nacl_signing

        BACKEND = "pynacl"
    except ImportError:
        pass


# --- zuiver Python (RFC 8032, paragraaf 6) -----------------------------------------------

_P = 2**255 - 19
_Q = 2**252 + 27742317777372353535851937790883648493


def _inv(x: int) -> int:
    return pow(x, _P - 2, _P)


_D = -121665 * _inv(121666) % _P
_SQRT_M1 = pow(2, (_P - 1) // 4, _P)


def _add(a, b):
    x1, y1, z1, t1 = a
    x2, y2, z2, t2 = b
    aa = (y1 - x1) * (y2 - x2) % _P
    bb = (y1 + x1) * (y2 + x2) % _P
    cc = 2 * t1 * t2 * _D % _P
    dd = 2 * z1 * z2 % _P
    e, f, g, h = bb - aa, dd - cc, dd + cc, bb + aa
    return (e * f % _P, g * h % _P, f * g % _P, e * h % _P)


def _mul(s: int, point):
    result = (0, 1, 1, 0)
    while s > 0:
        if s & 1:
            result = _add(result, point)
        point = _add(point, point)
        s >>= 1
    return result


def _equal(a, b) -> bool:
    return ((a[0] * b[2] - b[0] * a[2]) % _P == 0) and ((a[1] * b[2] - b[1] * a[2]) % _P == 0)


def _recover_x(y: int, sign: int):
    if y >= _P:
        return None
    x2 = (y * y - 1) * _inv(_D * y * y + 1)
    if x2 == 0:
        return None if sign else 0
    x = pow(x2, (_P + 3) // 8, _P)
    if (x * x - x2) % _P != 0:
        x = x * _SQRT_M1 % _P
    if (x * x - x2) % _P != 0:
        return None
    if (x & 1) != sign:
        x = _P - x
    return x


_GY = 4 * _inv(5) % _P
_GX = _recover_x(_GY, 0)
_G = (_GX, _GY, 1, _GX * _GY % _P)


def _compress(point) -> bytes:
    zinv = _inv(point[2])
    x = point[0] * zinv % _P
    y = point[1] * zinv % _P
    return int.to_bytes(y | ((x & 1) << 255), 32, "little")


def _decompress(data: bytes):
    if len(data) != 32:
        return None
    y = int.from_bytes(data, "little")
    sign = y >> 255
    y &= (1 << 255) - 1
    x = _recover_x(y, sign)
    if x is None:
        return None
    return (x, y, 1, x * y % _P)


def _expand(seed: bytes):
    h = hashlib.sha512(seed).digest()
    a = int.from_bytes(h[:32], "little")
    a &= (1 << 254) - 8
    a |= 1 << 254
    return a, h[32:]


def _hash_q(data: bytes) -> int:
    return int.from_bytes(hashlib.sha512(data).digest(), "little") % _Q


def _py_public(seed: bytes) -> bytes:
    a, _ = _expand(seed)
    return _compress(_mul(a, _G))


def _py_sign(seed: bytes, message: bytes) -> bytes:
    a, prefix = _expand(seed)
    public = _compress(_mul(a, _G))
    r = _hash_q(prefix + message)
    big_r = _compress(_mul(r, _G))
    h = _hash_q(big_r + public + message)
    s = (r + h * a) % _Q
    return big_r + int.to_bytes(s, 32, "little")


def _py_verify(public: bytes, message: bytes, signature: bytes) -> bool:
    point_a = _decompress(public)
    if point_a is None:
        return False
    point_r = _decompress(signature[:32])
    if point_r is None:
        return False
    s = int.from_bytes(signature[32:], "little")
    if s >= _Q:
        return False
    h = _hash_q(signature[:32] + public + message)
    return _equal(_mul(s, _G), _add(point_r, _mul(h, point_a)))


# --- openbare functies -------------------------------------------------------------------

def generate_seed() -> bytes:
    return os.urandom(32)


def _check(seed: bytes) -> None:
    if not isinstance(seed, (bytes, bytearray)) or len(seed) != 32:
        raise ValueError("een Ed25519-seed is 32 bytes")


def public_key(seed: bytes, backend: str | None = None) -> bytes:
    _check(seed)
    backend = backend or BACKEND
    if backend == "cryptography":
        pub = _CryptoPriv.from_private_bytes(bytes(seed)).public_key()
        return pub.public_bytes(_crypto_ser.Encoding.Raw, _crypto_ser.PublicFormat.Raw)
    if backend == "pynacl":
        return bytes(_nacl_signing.SigningKey(bytes(seed)).verify_key)
    return _py_public(bytes(seed))


def sign(seed: bytes, message: bytes, backend: str | None = None) -> bytes:
    _check(seed)
    backend = backend or BACKEND
    if backend == "cryptography":
        return _CryptoPriv.from_private_bytes(bytes(seed)).sign(message)
    if backend == "pynacl":
        return _nacl_signing.SigningKey(bytes(seed)).sign(message).signature
    return _py_sign(bytes(seed), message)


def verify(public: bytes, message: bytes, signature: bytes, backend: str | None = None) -> bool:
    if len(public) != 32 or len(signature) != 64:
        return False
    backend = backend or BACKEND
    if backend == "cryptography":
        try:
            _CryptoPub.from_public_bytes(bytes(public)).verify(bytes(signature), message)
            return True
        except (_CryptoInvalid, ValueError):
            return False
    if backend == "pynacl":
        try:
            _nacl_signing.VerifyKey(bytes(public)).verify(message, bytes(signature))
            return True
        except (_nacl_exc.BadSignatureError, ValueError):
            return False
    return _py_verify(bytes(public), message, bytes(signature))
