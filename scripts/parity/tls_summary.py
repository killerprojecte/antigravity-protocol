#!/usr/bin/env python3
"""Extract comparable ClientHello fields without retaining random/key material."""

import hashlib
import json
from pathlib import Path


def uint16(data):
    if len(data) != 2:
        raise ValueError("truncated uint16")
    return int.from_bytes(data, "big")


def words(data):
    if len(data) % 2:
        raise ValueError("odd-length uint16 vector")
    return [uint16(data[i:i + 2]) for i in range(0, len(data), 2)]


def client_hello(raw_hex):
    record = bytes.fromhex(raw_hex)
    if len(record) < 9 or record[0] != 22 or record[5] != 1:
        raise ValueError("expected a TLS handshake record containing ClientHello")
    if len(record) != 5 + uint16(record[3:5]):
        raise ValueError("incomplete first TLS record")
    body = record[9:]
    if len(body) != int.from_bytes(record[6:9], "big"):
        raise ValueError("fragmented/multiple handshake messages are not supported")
    pos = 34
    session_length = body[pos]
    pos += 1 + session_length
    length = uint16(body[pos:pos + 2])
    pos += 2
    ciphers = words(body[pos:pos + length])
    pos += length
    length = body[pos]
    pos += 1
    compression = list(body[pos:pos + length])
    pos += length
    length = uint16(body[pos:pos + 2])
    pos += 2
    end = pos + length
    if end != len(body):
        raise ValueError("invalid extension vector length")
    extensions, metadata = [], {}
    while pos < end:
        kind = uint16(body[pos:pos + 2])
        size = uint16(body[pos + 2:pos + 4])
        value = body[pos + 4:pos + 4 + size]
        pos += 4 + size
        if len(value) != size:
            raise ValueError("truncated extension")
        extensions.append({"type": kind, "length": size})
        if kind == 0:
            names, value = [], value[2:]
            while value:
                size = uint16(value[1:3])
                names.append(value[3:3 + size].decode("ascii"))
                value = value[3 + size:]
            metadata["server_names"] = names
        elif kind in (10, 13, 50):
            field = {10: "groups", 13: "signature_algorithms", 50: "certificate_signature_algorithms"}[kind]
            metadata[field] = words(value[2:])
        elif kind == 11:
            metadata["point_formats"] = list(value[1:])
        elif kind == 16:
            protocols, value = [], value[2:]
            while value:
                size = value[0]
                protocols.append(value[1:1 + size].decode("ascii"))
                value = value[1 + size:]
            metadata["alpn"] = protocols
        elif kind == 43:
            metadata["supported_versions"] = words(value[1:])
        elif kind == 51:
            shares, value = [], value[2:]
            while value:
                group, size = uint16(value[:2]), uint16(value[2:4])
                shares.append({"group": group, "length": size})
                value = value[4 + size:]
            metadata["key_shares"] = shares
        elif kind == 65037 and value and value[0] == 0:
            # ECH config ID, encapsulated key, and payload are intentionally
            # excluded: they are random, not stable fingerprint constants.
            encapsulated_length = uint16(value[6:8])
            payload_offset = 8 + encapsulated_length
            metadata["ech_outer"] = {
                "kdf": uint16(value[1:3]), "aead": uint16(value[3:5]),
                "encapsulated_key_length": encapsulated_length,
                "payload_length": uint16(value[payload_offset:payload_offset + 2]),
            }
        elif kind in (5, 18, 23, 35, 45, 65281):
            metadata["extension_" + str(kind)] = value.hex()
    result = {
        "record_version": uint16(record[1:3]),
        "legacy_version": uint16(body[:2]),
        "session_id_length": session_length,
        "cipher_suites": ciphers,
        "compression_methods": compression,
        "extensions": extensions,
        **metadata,
    }
    return result


def summarize(directory):
    directory = Path(directory)
    records = json.loads((directory / "requests-raw.json").read_text())
    hellos = json.loads((directory / "tls-client-hellos.json").read_text())
    result = []
    for hello in hellos:
        profile = client_hello(hello["client_hello"])
        result.append({
            "profile": profile,
            "profile_sha256": hashlib.sha256(json.dumps(profile, sort_keys=True).encode()).hexdigest(),
            "requests": [
                {"path": record["path"], "tls_version": record["tls_version"],
                 "tls_cipher": record["tls_cipher"], "tls_alpn": record["tls_alpn"]}
                for record in records if record.get("connection") == hello["connection"]
            ],
        })
    return result


if __name__ == "__main__":
    import argparse
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("capture_directory")
    args = parser.parse_args()
    print(json.dumps(summarize(args.capture_directory), indent=2))
