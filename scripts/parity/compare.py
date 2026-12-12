#!/usr/bin/env python3
"""Compare isolated capture/replay output; emit hashes and TLS metadata only."""

import argparse
import base64
from collections import Counter
import copy
import hashlib
import json
from pathlib import Path

from tls_summary import summarize


def sha256(data):
    return hashlib.sha256(data).hexdigest()


def records(directory):
    all_records = json.loads((directory / "requests-raw.json").read_text())
    return [record for record in all_records if record["path"] in ("/token", "/oauth2/v2/userinfo")
            or dict(record["headers"]).get("User-Agent", "").startswith("antigravity/cli/")]


def tls_profiles(directory):
    profiles = {}
    for connection in summarize(directory):
        if not connection["requests"]:
            continue
        profile = copy.deepcopy(connection["profile"])
        # Native GREASE chooses a random supported AEAD. Its value is reported
        # separately, while the stable envelope excludes that random choice.
        aead = profile.get("ech_outer", {}).pop("aead", None)
        key = sha256(json.dumps(profile, sort_keys=True).encode())
        entry = profiles.setdefault(key, {"profile": profile, "connections": 0, "observed_ech_aead_counts": Counter()})
        entry["connections"] += 1
        if aead is not None:
            entry["observed_ech_aead_counts"][str(aead)] += 1
    return list(profiles.values())


def compare(native, gateway, native_version, gateway_version):
    originals, replays = records(native), records(gateway)
    inference_paths = {"/v1internal:streamGenerateContent", "/v1internal:generateContent",
                       "/v1alpha:streamGenerateContent", "/v1alpha:generateContent"}
    for label, values in (("original", originals), ("gateway", replays)):
        if not any(record["method"] == "POST"
                   and record["path"].split("?", 1)[0] in inference_paths for record in values):
            raise ValueError(f"{label} capture has no native inference requests to compare")
    if len(originals) != len(replays):
        raise ValueError(f"filtered request count differs: {len(originals)} != {len(replays)}")
    requests = []
    for original, replay in zip(originals, replays):
        headers = dict(original["headers"])
        if (original["method"], original["path"]) != (replay["method"], replay["path"]):
            raise ValueError("request order differs; align matching fixture requests before comparison")
        original_headers = original["raw_http_headers"].encode("latin1")
        replay_headers = replay["raw_http_headers"].encode("latin1")
        original_body = base64.b64decode(original["wire_body_base64"], validate=True)
        replay_body = base64.b64decode(replay["wire_body_base64"], validate=True)
        requests.append({
            "method": original["method"], "host": headers["Host"], "path": original["path"],
            "header_names_in_order": [key for key, _ in original["headers"]],
            "raw_headers_equal": original_headers == replay_headers,
            "raw_body_equal": original_body == replay_body,
            "native_header_sha256": sha256(original_headers), "gateway_header_sha256": sha256(replay_headers),
            "native_body_sha256": sha256(original_body), "gateway_body_sha256": sha256(replay_body),
            "native_body_bytes": len(original_body), "gateway_body_bytes": len(replay_body),
            "content_encoding": headers.get("Content-Encoding", "identity"),
        })
    native_profiles, gateway_profiles = tls_profiles(native), tls_profiles(gateway)
    # Compare only the hosts actually replayed, including OAuth userinfo.
    hosts = {request["host"] for request in requests}
    native_profiles = [entry for entry in native_profiles if set(entry["profile"].get("server_names", [])) & hosts]
    gateway_profiles = [entry for entry in gateway_profiles if set(entry["profile"].get("server_names", [])) & hosts]
    shape = lambda values: {json.dumps(value["profile"], sort_keys=True) for value in values}
    native_meta = json.loads((native / "meta.json").read_text())
    gateway_meta = json.loads((gateway / "meta.json").read_text())
    return {
        "format": 1,
        "scope": "isolated synthetic request replay through production wire.Client.do and wire.NewTransport",
        "native_go_version": native_version,
        "gateway_go_version": gateway_version,
        "native_binary_sha256": native_meta.get("target_sha256"),
        "gateway_helper_sha256": gateway_meta.get("target_sha256"),
        "request_count": len(requests),
        "equal_raw_header_count": sum(request["raw_headers_equal"] for request in requests),
        "equal_raw_body_count": sum(request["raw_body_equal"] for request in requests),
        "client_hello_stable_fields_equal": shape(native_profiles) == shape(gateway_profiles),
        "requests": requests,
        "native_tls_profiles": native_profiles,
        "gateway_tls_profiles": gateway_profiles,
        "excluded": [
            "Gateway request body builders: replay uses native decoded request bodies as input.",
            "Gateway scheduling/orchestration: replay uses native recorded path order.",
            "Telemetry HTTP requests are not replayed.",
            "Random ClientHello bytes, session IDs, key material, GREASE config IDs and payloads.",
            "GREASE AEAD random choice: observed values are reported, not required to match per connection.",
            "Connection reuse and resumption: fixture server sends Connection: close.",
            "Real Google server responses, risk evaluation, timing, TCP behavior and unseen branches.",
        ],
    }


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("native_capture", type=Path)
    parser.add_argument("gateway_capture", type=Path)
    parser.add_argument("--native-go-version", required=True)
    parser.add_argument("--gateway-go-version", required=True)
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args()
    report = compare(args.native_capture, args.gateway_capture, args.native_go_version, args.gateway_go_version)
    args.out.parent.mkdir(parents=True, exist_ok=True)
    args.out.write_text(json.dumps(report, indent=2) + "\n")
    print(json.dumps({key: report[key] for key in (
        "request_count", "equal_raw_header_count", "equal_raw_body_count", "client_hello_stable_fields_equal")}, indent=2))
