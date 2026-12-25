import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import yaml

from scripts.migrate_v003 import migrate


class MigrateHomeTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.enterContext(patch.dict(os.environ, HOME=tmp.name, USERPROFILE=tmp.name))
        self.home = Path(tmp.name, "home")
        self.out = Path(tmp.name, "copy")
        self.memory = self.home / "services/memory"
        self.source = dict(fleet_id="f", agent_id="aaaaaa", thread_id="0", through=8)
        self.source["from"] = 2
        for agent in ("aaaaaa", "bbbbbb", "cccccc"):
            self.write(f"agents/{agent}/agent.json", {"id": agent, "autostart": True})
        self.write("fleet/supervisor.json", {"agent": {"id": "cccccc"}})
        self.write("agents/aaaaaa/threads/0/thread.json", {"id": "0"})
        self.write("agents/aaaaaa/modules/memory/old.md", "old private content")
        self.write("agents/aaaaaa/juex.yaml", "modules:\n  memory: {service: memory, enabled: true}\n")
        self.write("juex.yaml", 'fleet:\n  addr: "127.0.0.1:1234"\n  services: {}\nfleet_client: {}\n')
        self.write("services/memory/state/state.json", {"deleted": {"deleted": True}, "suppressed": [self.source]})
        for key in ("safe", "second", "deleted", "suppressed", "history"):
            meta = dict(id=key, name="Title", revision=1, summary="Useful", type="project",
                        created_at="2026-12-22T10:00:00Z", updated_at="2026-12-23T10:00:00Z")
            if key == "suppressed":
                meta["sources"] = [self.source]
            if key == "history":
                meta["facts"] = [{"status": "retracted"}]
            self.write(f"services/memory/memory/{key}.md", "---\n" + json.dumps(meta) + "\n---\n正文\n")

    def write(self, name, data):
        path = self.home / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(data if isinstance(data, str) else json.dumps(data))

    def test_private_copy_preserves_ordinary_agents_and_source(self):
        before = {p: p.read_bytes() for p in self.home.rglob("*") if p.is_file()}
        migrate(self.home)
        self.assertEqual(before, {p: p.read_bytes() for p in self.home.rglob("*") if p.is_file()})
        migrate(self.home, self.out, ["safe=bbbbbb"])
        self.assertEqual({p.name for p in (self.out / "agents").iterdir()}, {"aaaaaa", "bbbbbb"})
        self.assertTrue((self.out / "agents/aaaaaa/threads/0/thread.json").exists())
        private = self.out / "agents/bbbbbb/modules/memory/import-safe.md"
        self.assertEqual(list(self.out.rglob("*.md")), [private])
        _, header, body = private.read_text().split("---\n", 2)
        self.assertEqual(yaml.safe_load(header)["name"], "import-safe")
        self.assertEqual(body, "正文\n")
        self.assertEqual(yaml.safe_load((self.out / "juex.yaml").read_text()), {"fleet": {"addr": "127.0.0.1:1234"}})
        config = yaml.safe_load((self.out / "agents/aaaaaa/juex.yaml").read_text())
        self.assertEqual(config["modules"]["memory"], {"enabled": True})
        self.assertEqual(before, {p: p.read_bytes() for p in self.home.rglob("*") if p.is_file()})
        with self.assertRaises(ValueError):
            migrate(self.home, self.out)

    def test_refuses_unsafe_or_duplicate_assignments(self):
        for pairs in [["history=aaaaaa"], ["suppressed=bbbbbb"], ["deleted=aaaaaa"],
                      ["safe=cccccc"], ["safe=../bad"], ["safe=aaaaaa", "safe=bbbbbb"]]:
            with self.subTest(pairs=pairs), self.assertRaises(ValueError):
                migrate(self.home, self.out, pairs)
            self.assertFalse(self.out.exists())
        with self.assertRaises(ValueError):
            migrate(self.home, self.home / "out")

    def test_default_home_is_relocated_before_cutover(self):
        default = Path.home() / ".juex"
        self.home.rename(default)
        original = (default / "juex.yaml").read_bytes()
        with self.assertRaisesRegex(ValueError, "would inherit"):
            migrate(default, self.out)
        self.assertFalse(self.out.exists())
        backup = Path.home() / "rollback"
        default.rename(backup)
        migrate(backup, default, ["safe=bbbbbb"])
        self.assertEqual((backup / "juex.yaml").read_bytes(), original)
        self.assertEqual(yaml.safe_load((default / "juex.yaml").read_text()),
                         {"fleet": {"addr": "127.0.0.1:1234"}})
        self.assertTrue((default / "agents/bbbbbb/modules/memory/import-safe.md").is_file())

    def test_refuses_incomplete_snapshots(self):
        for name in ("services/memory/state/intent.json", "agents/aaaaaa/runtime.json",
                     "agents/aaaaaa/modules/memory-client/workers/id.json"):
            self.write(name, {})
            with self.assertRaises(ValueError):
                migrate(self.home, self.out)
            (self.home / name).unlink()
        (self.home / "agents/bbbbbb/modules").symlink_to(self.home)
        with self.assertRaises(ValueError):
            migrate(self.home, self.out, ["safe=bbbbbb"])
        self.assertFalse(self.out.exists())
