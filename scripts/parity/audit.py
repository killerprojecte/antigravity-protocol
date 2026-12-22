#!/usr/bin/env python3
"""Audit a checksum-pinned official release against loopback-only synthetic services.

Raw captures live in a temporary directory and are never published. Only hashes,
protocol metadata and synthetic response outcomes enter the report. The existing
capture harness refuses to run without an isolated, loopback-only network.
"""

import argparse
from datetime import datetime, timedelta, timezone
import hashlib
import json
import mmap
from pathlib import Path
import shutil
import subprocess
import tarfile
import tempfile
import urllib.request

from compare import compare, records


ROOT = Path(__file__).resolve().parents[2]


def digest(path, algorithm="sha256"):
    value = hashlib.new(algorithm)
    with path.open("rb") as source:
        while block := source.read(1024 * 1024):
            value.update(block)
    return value.hexdigest()


def download(profile, directory):
    archive = directory / "official.tar.gz"
    with urllib.request.urlopen(profile["archive_url"], timeout=60) as source, archive.open("wb") as output:
        shutil.copyfileobj(source, output)
    if digest(archive, "sha512") != profile["archive_sha512"]:
        raise RuntimeError("Official release archive SHA-512 mismatch")
    binary = directory / "antigravity"
    with tarfile.open(archive, "r:gz") as contents:
        members = [member for member in contents.getmembers()
                   if member.isfile() and Path(member.name).name == "antigravity"]
        if len(members) != 1:
            raise RuntimeError("Official archive must contain exactly one antigravity executable")
        with contents.extractfile(members[0]) as source, binary.open("wb") as output:
            shutil.copyfileobj(source, output)
    if digest(binary) != profile["executable_sha256"]:
        raise RuntimeError("Official release executable SHA-256 mismatch")
    binary.chmod(0o700)
    return binary, digest(archive)


def build_info(go, binary):
    lines = subprocess.check_output([go, "version", "-m", str(binary)], text=True).splitlines()
    return [lines[0].split(":", 1)[1].strip(),
            *[line.strip() for line in lines[1:] if line.strip().startswith("build\t")]]


def official_build_info(binary):
    # Google's PIE layout is not recognized by public `go version -m`, but
    # retains Go's inline buildinfo format. Read it without executing the CLI.
    with binary.open("rb") as source, mmap.mmap(source.fileno(), 0, access=mmap.ACCESS_READ) as data:
        offset = data.find(b"\xff Go buildinf:")
        if offset < 0 or data[offset + 14] != 8 or not data[offset + 15] & 2:
            raise RuntimeError("Official executable lacks the expected inline Go build information")

        def read_string(position):
            length = 0
            for shift in range(0, 70, 7):
                byte = data[position]
                position += 1
                length |= (byte & 0x7f) << shift
                if not byte & 0x80:
                    if length > 1024 * 1024 or position + length > len(data):
                        break
                    return data[position:position + length], position + length
            raise RuntimeError("Invalid inline Go build information length")

        version, position = read_string(offset + 32)
        module, _ = read_string(position)
        if len(module) < 33 or module[-17] != 10:
            raise RuntimeError("Invalid inline Go module information")
        lines = module[16:-16].decode().splitlines()
        return [version.decode(), *[line for line in lines if line.startswith("build\t")]]


def capture(target, directory, flags, arguments):
    command = ["unshare", "--user", "--map-root-user", "--net", "python3",
               str(ROOT / "scripts/parity/capture.py"), "--target", str(target),
               "--out", str(directory), "--timeout", "45", "--quiet", *flags, "--", *arguments]
    result = subprocess.run(command, cwd=ROOT, capture_output=True, text=True, timeout=60)
    if result.returncode:
        # Only the harness/namespace diagnostics are surfaced. The target's
        # stdout/stderr and request bodies remain private temporary files.
        raise RuntimeError("Isolated capture harness failed: " + result.stderr[-2000:])
    meta = json.loads((directory / "meta.json").read_text())
    if meta["timed_out"] or meta["returncode"] != 0:
        requests = json.loads((directory / "requests-raw.json").read_text())
        print("AGP_PARITY_DIAGNOSTIC=" + json.dumps({
            "case": directory.name, "returncode": meta["returncode"], "timed_out": meta["timed_out"],
            "requests": [{"method": item["method"], "path": item["path"].split("?", 1)[0],
                          "response_status": item.get("response_status")} for item in requests],
        }, separators=(",", ":")), flush=True)
        raise RuntimeError(f"Isolated target failed: returncode={meta['returncode']}, timeout={meta['timed_out']}")
    if meta["interfaces"] != ["lo"] or meta["external_routes"]:
        raise RuntimeError("Capture did not establish loopback-only isolation")
    return meta


def capture_official(official, work, route, flags, arguments, expected_ua):
    # CLI 1.6.2 produced two consecutive empty startups in CI. Give only
    # that signature a third isolated launch, never a failed inference.
    max_attempts = 3
    for attempt in range(1, max_attempts + 1):
        directory = work / f"{route}-official-{attempt}"
        meta = capture(official, directory, flags, arguments)
        # Inspect unfiltered paths: a different route or User-Agent must never
        # turn an actual inference into a retryable empty startup.
        raw = json.loads((directory / "requests-raw.json").read_text())
        paths = [r["path"].split("?", 1)[0] for r in raw]
        generated = [path for path in paths if "generatecontent" in path.lower()]
        lines = (directory / "stdout.txt").read_bytes().splitlines()
        event = json.loads(lines[-1]) if lines else {}
        result = event.get("result", {}) if event.get("event") == "result" else {}
        success = result.get("status") == "SUCCESS"
        fixture_ok = success and result.get("response", "").strip() == "FIXTURE_OK"
        if len(generated) == 1 and fixture_ok:
            observation = native_observation(directory, route, expected_ua)
            observation.update(target_args=meta["target_args"], capture_attempts=attempt)
            return directory, observation

        empty_start = (not generated and success and result.get("response") == ""
                       and result.get("usage", {}).get("total_tokens") == 0
                       and b"warning: run ended with no output and no recorded error"
                       in (directory / "stderr.txt").read_bytes())
        retrying = empty_start and attempt < max_attempts
        print("AGP_PARITY_DIAGNOSTIC=" + json.dumps({
            "case": directory.name, "inference_count": len(generated),
            "result_success": success, "fixture_ok": fixture_ok,
            "empty_start": empty_start, "retrying": retrying,
            "requests": [{"path": path, "response_status": r.get("response_status")}
                         for path, r in zip(paths, raw)],
        }, separators=(",", ":")), flush=True)
        if not retrying:
            raise RuntimeError(f"{route} expected one inference and final FIXTURE_OK; "
                               f"got {len(generated)} inference(s), fixture_ok={fixture_ok}")


def native_observation(directory, route, expected_ua):
    selected = records(directory)
    prefix = "/v1internal:" if route == "ccpa" else "/v1alpha:"
    inferences = [record for record in selected if record["method"] == "POST"
                  and record["path"].split("?", 1)[0] == prefix + "streamGenerateContent"]
    if len(inferences) != 1:
        raise RuntimeError(f"{route} expected exactly one POST to {prefix}streamGenerateContent; got {len(inferences)}")
    oauth = {}
    for record in selected:
        headers = dict(record["headers"])
        if record["path"] in ("/token", "/oauth2/v2/userinfo"):
            oauth[record["path"]] = headers.get("User-Agent")
        elif headers.get("User-Agent") != expected_ua:
            raise RuntimeError(f"{route} official CLI User-Agent differs from the release identity")
        if record["http_version"] != "HTTP/1.1" or record["tls_alpn"] != "http/1.1":
            raise RuntimeError(f"{route} negotiated a different ordinary HTTP protocol")
    if oauth != {"/token": "Go-http-client/1.1", "/oauth2/v2/userinfo": "Go-http-client/1.1"}:
        raise RuntimeError(f"{route} did not exercise both expected OAuth User-Agents")
    inference = inferences[0]
    if dict(inference["headers"]).get("Content-Encoding") != "gzip":
        raise RuntimeError(f"{route} did not send a compressed inference request")
    body = json.loads(inference["body"])
    request = body.get("request", body)
    return {
        "capture_sha256": digest(directory / "requests-raw.json"),
        "request_count": len(selected), "inference_count": len(inferences),
        "completed_fixture_output": True, "inference_user_agent": expected_ua,
        "oauth_user_agents": oauth, "http_version": inference["http_version"],
        "tls_version": inference["tls_version"], "tls_alpn": inference["tls_alpn"],
        "inference_decoded_bytes": inference["decoded_bytes"],
        "inference_wire_bytes": inference["body_bytes"],
        "inference_content_encoding": "gzip", "request_keys": sorted(request),
        "tool_config_present": "toolConfig" in request,
        "control_paths": sorted({record["path"] for record in selected
                                 if "GenerateContent" not in record["path"]}),
    }


def compact_profiles(comparison, profiles):
    for key in ("native_tls_profiles", "gateway_tls_profiles"):
        compact = []
        for entry in comparison[key]:
            checksum = hashlib.sha256(json.dumps(entry["profile"], sort_keys=True).encode()).hexdigest()
            profiles[checksum] = entry["profile"]
            compact.append({"profile_sha256": checksum, "connections": entry["connections"],
                            "observed_ech_aead_counts": entry["observed_ech_aead_counts"]})
        comparison[key] = compact


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--profile", type=Path, required=True)
    parser.add_argument("--probe", type=Path, required=True)
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--go", default="go")
    args = parser.parse_args()
    profile = json.loads(args.profile.read_text())
    version = profile["cli_version"]
    identity = json.loads((ROOT / f"internal/wire/testdata/native-user-agent-{version}.json").read_text())
    probe = args.probe.resolve(strict=True)
    args.out.mkdir(parents=True, exist_ok=True)
    routes, observations, profiles = {}, {}, {}
    with tempfile.TemporaryDirectory(prefix="agp-isolated-parity-") as temporary:
        work = Path(temporary)
        official, archive_sha256 = download(profile, work)
        official_build, gateway_build = official_build_info(official), build_info(args.go, probe)
        for route in ("ccpa", "aicode"):
            replay_dir = work / (route + "-gateway")
            flags = ["--expired", "--env", "AGY_GZIP_REQUEST_MIN_BYTES=1"]
            if route == "aicode":
                flags += ["--env", "USE_AICODE=true", "--fixture-response",
                          str(ROOT / "internal/wire/testdata/native-inference-wire-1.5.28.json"),
                          "--fixture-case", "aicode-baseline"]
            native_dir, observations[route] = capture_official(
                official, work, route, flags,
                ["--print", "Return FIXTURE_OK.", "--model", "gemini-3-pro-high", "--output-format", "stream-json"],
                identity["inference_user_agent"])
            observations[route]["fixture_configuration"] = {
                "AGY_GZIP_REQUEST_MIN_BYTES": "1", "USE_AICODE": str(route == "aicode").lower(),
                "expired_synthetic_credentials": True,
                "response_fixture": "native-inference-wire-1.5.28.json#cases:aicode-baseline" if route == "aicode" else "capture.py defaults",
                "note": "Only synthetic response inputs are reused; all observations are fresh executions of the pinned release.",
            }
            (replay_dir / "workspace").mkdir(parents=True)
            shutil.copyfile(native_dir / "requests-raw.json", replay_dir / "workspace/replay.json")
            capture(probe, replay_dir, ["--env", "AGP_TRANSPORT_CAPTURE_INPUT=/work/replay.json"],
                    ["--test.run=^TestTransportCaptureHelper$", "--test.v"])
            comparison = compare(native_dir, replay_dir, official_build[0], gateway_build[0])
            if (comparison["request_count"] != comparison["equal_raw_header_count"]
                    or comparison["request_count"] != comparison["equal_raw_body_count"]
                    or not comparison["native_tls_profiles"] or not comparison["gateway_tls_profiles"]
                    or not comparison["client_hello_stable_fields_equal"]):
                print("AGP_PARITY_DIAGNOSTIC=" + json.dumps(comparison, separators=(",", ":")), flush=True)
                raise RuntimeError(f"{route} raw HTTP/body or stable TLS fields changed")
            compact_profiles(comparison, profiles)
            routes[route] = comparison
        expected_profile = json.loads((ROOT / "internal/wire/testdata/native-tls-clienthello.json").read_text())
        reference_profiles = [value for value in profiles.values()
                              if value.get("server_names") == expected_profile["server_names"]]
        if not reference_profiles or any(value != expected_profile for value in reference_profiles):
            raise RuntimeError("Fresh original/replay ClientHello differs from the pinned build-gate fixture")
        report = {
            "format": 2, "audit_date": datetime.now(timezone(timedelta(hours=8))).date().isoformat(),
            "native_version": version, "native_build_cl": identity["native_build_cl"],
            "native_binary_sha256": digest(official), "native_archive_sha256": archive_sha256,
            "scope": "Fresh official CLI captures and same-input replay through production wire.Client.do and wire.NewTransport, confined to loopback-only namespaces with synthetic credentials.",
            "request_count": sum(route["request_count"] for route in routes.values()),
            "equal_raw_header_count": sum(route["equal_raw_header_count"] for route in routes.values()),
            "equal_raw_body_count": sum(route["equal_raw_body_count"] for route in routes.values()),
            "client_hello_stable_fields_equal": True, "routes": routes,
            "native_observations": observations, "tls_profiles_by_sha256": profiles,
            "native_tls_profile_reference": {
                "path": "internal/wire/testdata/native-tls-clienthello.json",
                "sha256": digest(ROOT / "internal/wire/testdata/native-tls-clienthello.json"),
                "fresh_observations_match": True,
            },
            "gateway_helper_build_info": gateway_build, "gateway_helper_sha256": digest(probe),
            "official_build_info": official_build,
            "production_requests": 0,
            "harness_sha256": {name: digest(ROOT / "scripts/parity" / name)
                               for name in ("audit.py", "capture.py", "compare.py", "tls_summary.py")},
            "security": "Standard Go certificate verification and TLS stack are unchanged. The fixture CA is trusted only inside the isolated test process. No custom ClientHello serializer is used.",
        }
        # A committed fixture can include a previous CI run's provenance.
        # Fresh captures must not inherit that run/job/commit attribution.
        identity.pop("ci_evidence", None)
        identity.update({
            "observation": "Fresh unmodified official executable capture against synthetic credentials in a loopback-only namespace and isolated filesystem. No production requests.",
            "audit_date": report["audit_date"], "native_runtime": official_build[0],
            "capture_sha256": observations["ccpa"]["capture_sha256"],
            "oauth_user_agents": observations["ccpa"]["oauth_user_agents"],
        })
        for name, value in ((f"transport-parity-{version}.json", report),
                            (f"native-user-agent-{version}.json", identity)):
            (args.out / name).write_text(json.dumps(value, indent=2) + "\n")
        summary = {key: report[key] for key in ("native_version", "request_count", "equal_raw_header_count",
                                               "equal_raw_body_count", "client_hello_stable_fields_equal")}
        print("AGP_PARITY_SUMMARY=" + json.dumps(summary, separators=(",", ":")))
        # Bounded sanitized JSON markers also permit authenticated log readback
        # when the caller cannot download GitHub's binary artifact archive.
        print("AGP_PARITY_REPORT=" + json.dumps(report, separators=(",", ":")))
        print("AGP_UA_REPORT=" + json.dumps(identity, separators=(",", ":")))


if __name__ == "__main__":
    main()
