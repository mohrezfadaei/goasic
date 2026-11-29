#!/usr/bin/env python3
"""Exercise the compiled CLI against unmodified UpstreamData RPC handlers.

Run with the simulator's virtualenv Python. Exit 1 means compatibility failures;
the JSON report records the command outputs and upstream reference replies.
"""

import argparse
import asyncio
from datetime import datetime, timezone
import json
import logging
import math
from pathlib import Path
import subprocess
import sys


ROOT = Path(__file__).resolve().parents[1]


async def reference_query(port, command):
    reader, writer = await asyncio.open_connection("127.0.0.1", port)
    try:
        writer.write(json.dumps({"command": command}).encode())
        await writer.drain()
        reply = await asyncio.wait_for(reader.read(), timeout=5)
        return json.loads(reply.rstrip(b"\0"))
    finally:
        writer.close()
        await writer.wait_closed()


async def execute(binary, args):
    process = await asyncio.create_subprocess_exec(
        str(binary), *args, stdout=asyncio.subprocess.PIPE, stderr=asyncio.subprocess.PIPE
    )
    try:
        stdout, stderr = await asyncio.wait_for(process.communicate(), timeout=10)
    except (TimeoutError, asyncio.CancelledError):
        if process.returncode is None:
            process.kill()
        await process.communicate()
        raise
    return {
        "command": args,
        "exit_code": process.returncode,
        "stdout": stdout.decode(),
        "stderr": stderr.decode().strip(),
    }


def require(condition, message):
    if not condition:
        raise ValueError(message)


def check_summary(summary, reference):
    if "SUMMARY" in reference["summary"]:
        source = reference["summary"]["SUMMARY"][0]
    else:
        # Whatsminer exposes per-board devs instead of a summary command.
        # Derive an independent expected aggregate from the upstream reply.
        boards = reference["devs"]["DEVS"]
        require(boards, "simulator returned no boards")
        source = {
            "MHS av": sum(board["MHS av"] for board in boards),
            "Elapsed": min(board["Device Elapsed"] for board in boards),
            **{field: sum(board[field] for board in boards) for field in ("Accepted", "Rejected", "Hardware Errors")},
        }
    for original, normalized in (
        ("Accepted", "accepted_shares"),
        ("Rejected", "rejected_shares"),
        ("Hardware Errors", "hardware_errors"),
    ):
        if original in source:
            require(summary.get(normalized) == source[original], f"incorrect {normalized}")
    if "Elapsed" in source:
        require(summary.get("uptime_seconds", -1) >= source["Elapsed"], "missing or incorrect uptime")
    for field, scale in (("MHS av", 1e6), ("GHS av", 1e9), ("THS av", 1e12)):
        if field in source:
            expected = source[field] * scale
            actual = summary.get("average_hashrate_hps")
            require(
                actual is not None and math.isclose(actual, expected, rel_tol=1e-9),
                f"{field} requires average_hashrate_hps={expected:g}; got {actual}",
            )
            break


def validate(name, result, reference):
    require(result["exit_code"] == 0, result["stderr"] or f"exit {result['exit_code']}")
    if name == "watch":
        records = [json.loads(line) for line in result["stdout"].splitlines()]
        require(len(records) == 2, "watch did not produce two samples")
        for record in records:
            require(record.get("observed_at"), "missing sample timestamp")
            require("error" not in record, record.get("error"))
            check_summary(record["summary"], reference)
        return
    output = json.loads(result["stdout"])
    if name == "identify":
        if "VERSION" in reference["version"]:
            version = reference["version"]["VERSION"][0]
            firmware = next(key for key in ("CGMiner", "BMMiner", "BTMiner") if key in version)
            expected = {"firmware": firmware, "version": version[firmware], "api_version": version["API"]}
            kind = version.get("Type", "").strip()
            if kind.startswith("Antminer "):
                expected.update(make="Bitmain", model=kind.removeprefix("Antminer ").strip())
            elif kind:
                expected["model"] = kind
        else:
            version = reference["get_version"]["Msg"]
            expected = {"firmware": "BTMiner", "version": version["fw_ver"], "api_version": version["api_ver"].removeprefix("whatsminer v"), "make": "MicroBT"}
            details = reference["devdetails"].get("DEVDETAILS") or [{}]
            if details[0].get("Model", "").strip():
                expected["model"] = details[0]["Model"].strip()
        require(output == expected, f"incorrect firmware identity: {output} != {expected}")
    elif name == "summary":
        check_summary(output, reference)
    elif name == "pools":
        expected = reference["pools"]["POOLS"]
        require(len(output) == len(expected), "incorrect pool count")
        for pool, source in zip(output, expected):
            for normalized, original in (("id", "POOL"), ("url", "URL"), ("user", "User"), ("status", "Status"), ("accepted_shares", "Accepted")):
                require(pool[normalized] == source[original], f"incorrect pool {normalized}")
    else:
        require(output["complete"] and len(output["results"]) == 1, "incomplete or duplicated discovery results")
        entry = output["results"][0]
        require(entry["detected"], entry.get("error", "miner was not detected"))


async def test_all(args):
    # Import upstream without editing or replacing its implementations.
    sys.path.insert(0, str(args.simulator))
    from asic_simulator.simulators import MINER_SIMULATORS

    logging.disable(logging.CRITICAL)
    report = {
        "tested_at": datetime.now(timezone.utc).isoformat(),
        "simulator_commit": subprocess.check_output(
            ["git", "-C", str(args.simulator), "rev-parse", "HEAD"], text=True
        ).strip(),
        "goasic_commit": subprocess.check_output(
            ["git", "-C", str(ROOT), "rev-parse", "HEAD"], text=True
        ).strip(),
        "goasic_dirty": bool(subprocess.check_output(
            ["git", "-C", str(ROOT), "status", "--porcelain"], text=True
        ).strip()),
        "scope": "Compiled CLI against upstream RPC listeners on ephemeral loopback ports; web APIs are not exercised.",
        "models": [],
    }
    names = ("identify", "summary", "pools", "scan", "subnet", "watch")
    print(f"{'MODEL':28} " + " ".join(f"{name:8}" for name in names))
    for family, firmwares in MINER_SIMULATORS.items():
        for firmware, models in firmwares.items():
            for model, simulator in models.items():
                server = await simulator.rpc._start_server("127.0.0.1", 0)
                if server is None:
                    raise RuntimeError(f"could not start simulator for {model}")
                async with server:
                    port = server.sockets[0].getsockname()[1]
                    address = f"127.0.0.1:{port}"
                    reference = {
                        command: await reference_query(port, command)
                        for command in ("version", "summary", "pools")
                    }
                    if family == "whatsminer":
                        for command in ("get_version", "devdetails", "devs"):
                            reference[command] = await reference_query(port, command)
                    entry = {"family": family, "firmware": firmware, "model": model, "reference": reference, "checks": {}}
                    commands = {
                        "identify": ["identify", address],
                        "summary": ["summary", address],
                        "pools": ["pools", address],
                        "scan": ["scan", address, address],
                        "subnet": ["scan", "-cidr", "127.0.0.1/32", "-port", str(port)],
                        "watch": ["watch", "-count", "2", "-interval", "10ms", address],
                    }
                    for name, command in commands.items():
                        result = await execute(args.binary, command)
                        try:
                            validate(name, result, reference)
                            result.update(passed=True, detail="ok")
                        except (KeyError, ValueError, StopIteration) as error:
                            result.update(passed=False, detail=str(error))
                        entry["checks"][name] = result
                    report["models"].append(entry)
                    label = f"{family}/{model}"
                    print(f"{label:28} " + " ".join(f"{'PASS' if entry['checks'][name]['passed'] else 'FAIL':8}" for name in names))
    checks = [check for entry in report["models"] for check in entry["checks"].values()]
    report["passed"] = sum(check["passed"] for check in checks)
    report["failed"] = len(checks) - report["passed"]
    args.report.parent.mkdir(parents=True, exist_ok=True)
    args.report.write_text(json.dumps(report, indent=2) + "\n")
    print(f"\n{report['passed']} passed; {report['failed']} failed. Report: {args.report}")
    return 1 if report["failed"] else 0


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--simulator", type=Path, default=ROOT / "asic_simulator")
    parser.add_argument("--binary", type=Path, default=ROOT / "bin/goasic")
    parser.add_argument("--report", type=Path, default=ROOT / "bin/asic-simulator-report.json")
    args = parser.parse_args()
    for name in ("simulator", "binary", "report"):
        setattr(args, name, getattr(args, name).resolve())
    return asyncio.run(test_all(args))


if __name__ == "__main__":
    sys.exit(main())
