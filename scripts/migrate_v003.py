"""Stage an offline v0.0.3 Home as independent local Agents. No in-place writes."""

import argparse
import json
import os
from pathlib import Path
import re
import shutil
from tempfile import TemporaryDirectory

import yaml


def read_json(path):
    return json.loads(path.read_text(encoding="utf-8"))


def local_config(path):
    # Edit YAML nodes so tagged secrets, string IDs and model options keep their types.
    if not path.exists():
        return None
    docs = list(yaml.compose_all(path.read_text(encoding="utf-8")))
    changed = False
    for doc in docs:
        for prefix, keys in [
            ((), {"fleet_client"}),
            (("fleet",), {"supervisor", "services"}),
            (("modules", "memory"), {"profile", "service"}),
        ]:
            node = doc
            for part in prefix:
                if not isinstance(node, yaml.MappingNode):
                    break
                node = next((v for k, v in node.value if k.value == part), None)
            if isinstance(node, yaml.MappingNode):
                keep = [(k, v) for k, v in node.value if k.value not in keys]
                if len(keep) != len(node.value):
                    changed = True
                    node.value = keep
    return yaml.serialize_all(docs, allow_unicode=True) if changed else None


def blocked(entry, state):
    if entry.get("facts") or entry.get("entities"):
        return "structured history requires review"
    if (state.get("deleted") or {}).get(entry["id"]):
        return "deleted"
    for src in entry.get("sources") or []:
        for fence in state.get("suppressed") or []:
            if (all(src[k] == fence[k] for k in ("fleet_id", "agent_id", "thread_id"))
                    and src["from"] <= fence["through"] and fence["from"] <= src["through"]):
                return "suppressed"
    return ""


def memories(service):
    state_dir = service / "state"
    if (state_dir / "intent.json").exists():
        raise ValueError("Resolve the interrupted commit with v0.0.3 before taking a snapshot")
    if not service.exists():
        return
    state = read_json(state_dir / "state.json")
    for path in sorted((service / "memory").glob("*.md")):
        if path.is_symlink():
            raise ValueError(f"Symlink in memory {path}")
        header, body = path.read_bytes().decode("utf-8").split("\n---\n", 1)
        entry = json.loads(header.removeprefix("---\n"))
        key = entry["id"]
        if (not header.startswith("---\n") or path.stem != key or entry["revision"] < 1
                or not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}", key)):
            raise ValueError(f"Invalid document {path}")
        reason = blocked(entry, state)
        print(f"{key}\t{reason or entry['name']}")
        if reason:
            continue
        # Prefix also keeps Windows device names and MEMORY.md out of the namespace.
        name = "import-" + key
        meta = {k: entry[k] for k in ("type", "created_at", "updated_at")}
        meta.update(name=name, description=f"{entry['name']} — {entry['summary']}")
        if meta["type"] not in ("project", "user", "feedback", "reference"):
            raise ValueError(f"Unknown type for {key}")
        yield key, (name, "---\n" + json.dumps(meta, ensure_ascii=False) + "\n---\n" + body)


def migrate(source, output=None, assignments=()):
    home = source.resolve(strict=True)
    for component in ("agents", "fleet", "services", "services/memory",
                      "services/memory/state", "services/memory/memory"):
        if (home / component).is_symlink():
            raise ValueError(f"Symlink in snapshot {component}")
    binding = home / "fleet/supervisor.json"
    service = home / "services/memory"
    if not binding.exists() and not (service / "state/state.json").exists():
        raise ValueError("Expected a v0.0.3 snapshot with a Supervisor binding or Memory state")
    if output and (os.path.lexists(output) or output.resolve().is_relative_to(home)):
        raise ValueError("Choose a new destination outside the source Home")

    supervisors = set()
    if binding.exists():
        data = read_json(binding)
        supervisors.update(data.get("retained_agent_ids") or [])
        supervisors.add(data["agent"]["id"])
    exclude = {Path("run"), Path(".locks"), Path("services"), Path("fleet")}
    agents = set()
    configs = [Path("juex.yaml")]
    for agent in sorted((home / "agents").iterdir()):
        key = agent.name
        rel = agent.relative_to(home)
        if key in supervisors:
            exclude.add(rel)
            continue
        if agent.is_symlink() or (agent / "modules").is_symlink():
            raise ValueError(f"Symlink in Agent {key}")
        if not re.fullmatch("[a-z2-7]{6}", key) or read_json(agent / "agent.json")["id"] != key:
            raise ValueError(f"Invalid Agent identity {key}")
        if (agent / "runtime.json").exists():
            raise ValueError(f"Stop {key} before taking the snapshot")
        if any((agent / "modules/memory-client/workers").glob("*.json")):
            raise ValueError(f"Restricted workers require manual review for {key}")
        agents.add(key)
        configs.append(rel / "juex.yaml")
        # Dormant pre-service files may contain knowledge since deleted or suppressed.
        exclude.update({rel / "modules/memory", rel / "modules/memory-client"})
        print(f"Agent {key}")
    available = dict(memories(service))
    files = {}
    for pair in assignments:
        key, agent = pair.split("=", 1)
        if agent not in agents or key not in available:
            raise ValueError(f"Invalid or blocked assignment {pair}")
        name, text = available.pop(key)
        rel = Path("agents", agent, "modules", "memory", name + ".md")
        if any(str(rel).casefold() == str(other).casefold() for other in files):
            raise ValueError(f"Conflicting destination for {pair}")
        files[rel] = text
        print(f"{key} -> {agent}")
    for rel in configs:
        if (home / rel).is_symlink():
            raise ValueError(f"Symlink in config {rel}")
        if (body := local_config(home / rel)) is not None:
            files[rel] = body
    if output is None:
        return

    # An instance Home still reads the default Home first. Keep the original
    # intact and require an isolated preview or a separate rollback directory.
    default = Path.home() / ".juex" / "juex.yaml"
    if local_config(default) is not None:
        raise ValueError(
            f"JUEX_HOME would inherit retired settings from {default}. "
            "Validate with an isolated HOME, then relocate the stopped default "
            "Home to a rollback directory before switching."
        )

    def ignored(directory, names):
        rel = Path(directory).relative_to(home)
        return [name for name in names if rel / name in exclude]

    # Stage under a private parent. Reject symlinks in all write paths, including
    # directory components, so no write can escape back into the source.
    with TemporaryDirectory(dir=output.parent) as tmp:
        dest = Path(tmp, "home")
        shutil.copytree(home, dest, ignore=ignored, symlinks=True)
        dest.chmod(0o700)
        for rel, text in files.items():
            path = dest / rel
            if any((dest / part).is_symlink() for part in [rel, *rel.parents]):
                raise ValueError(f"Symlink in destination {rel}")
            path.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
            path.write_text(text, encoding="utf-8")
            path.chmod(0o600)
        dest.rename(output)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("snapshot", type=Path)
    parser.add_argument("--output", type=Path, help="new Home; omission runs a preview")
    parser.add_argument("--assign", action="append", default=[], metavar="MEMORY_ID=AGENT_ID")
    args = parser.parse_args()
    migrate(args.snapshot, args.output, args.assign)
