import importlib.util
import json
import stat
import tempfile
import unittest
from pathlib import Path


MODULE_PATH = Path(__file__).with_name("render_mediamtx_config.py")
SPEC = importlib.util.spec_from_file_location("render_mediamtx_config", MODULE_PATH)
MODULE = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(MODULE)


class RenderMediaMTXConfigTest(unittest.TestCase):
    def setUp(self):
        self.settings = {
            "MEDIAMTX_STATION_SOURCE_CIDR": "192.0.2.16/28",
            "MEDIAMTX_PILOT_AGENT": "pilot-agent",
            "MEDIAMTX_PILOT_NODE": "pilot-node",
            "MEDIAMTX_ICE_ADDITIONAL_HOST": "media.example.invalid",
        }
        self.credentials = {
            "publishUser": "publisher",
            "publishPassword": "publish-test-only",
            "readerUser": "reader",
            "readerPassword": "reader-test-only",
            "controlUser": "controller",
            "controlPassword": "control-test-only",
        }

    def test_render_materializes_cidr_paths_and_role_permissions(self):
        config = json.loads(MODULE.render(self.settings, self.credentials))
        publisher, reader, controller = config["authInternalUsers"]
        paths = [f"pilot-agent/pilot-node/{view}" for view in ("head", "torso", "wrist_left", "wrist_right")]
        self.assertEqual(publisher, {
            "user": "publisher", "pass": "publish-test-only", "ips": ["192.0.2.16/28"],
            "permissions": [{"action": "publish", "path": path} for path in paths],
        })
        self.assertEqual(reader["permissions"], [{"action": "read", "path": path} for path in paths])
        self.assertEqual((reader["ips"], controller["ips"]), ([], []))
        self.assertEqual(controller["permissions"], [{"action": "api"}])
        self.assertEqual(config["webrtcAdditionalHosts"], ["media.example.invalid"])

    def test_rejects_invalid_cidr_and_shared_roles(self):
        invalid_settings = {**self.settings, "MEDIAMTX_STATION_SOURCE_CIDR": "not-a-cidr"}
        with self.assertRaises(ValueError):
            MODULE.render(invalid_settings, self.credentials)
        shared_user = {**self.credentials, "controlUser": "reader"}
        with self.assertRaises(ValueError):
            MODULE.render(self.settings, shared_user)

    def test_protected_json_rejects_permissive_permissions(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "credentials.json"
            path.write_text(json.dumps(self.credentials), encoding="utf-8")
            path.chmod(0o644)
            with self.assertRaises(ValueError):
                MODULE.read_protected_json(path)

    def test_output_is_atomic_and_mode_0600(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "nested" / "mediamtx.yml"
            MODULE.write_private_file(path, "test\n")
            self.assertEqual(path.read_text(encoding="utf-8"), "test\n")
            self.assertEqual(stat.S_IMODE(path.stat().st_mode), 0o600)


if __name__ == "__main__":
    unittest.main()
