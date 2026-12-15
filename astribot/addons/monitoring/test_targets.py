import hashlib
import unittest
from targets import compile_targets


class Identity(unittest.TestCase):
    def test_verified_snapshot(self):
        uid = "12345678-1234-1234-1234-123456789abc"
        mid = "22345678-1234-1234-1234-123456789abc"
        row = {"metadata": {"name": "r", "uid": uid},
               "status": {"nodeInfo": {"architecture": "amd64", "operatingSystem": "linux"}}}
        node = {"metadata": {"name": "r", "namespace": "a", "uid": mid},
                "status": {"kubernetesNodeUID": uid}}
        expected = f"r:{uid}:{mid}"
        site = dict(cluster="a", nodes=["r"], sha256=hashlib.sha256(expected.encode()).hexdigest())
        self.assertEqual(compile_targets(site, dict(items=[row]), [node]), expected)
        for change in [dict(namespace="b"), dict(uid=uid), dict(deletionTimestamp="now")]:
            with self.assertRaises(ValueError):
                compile_targets(site, dict(items=[row]), [dict(node, metadata=node["metadata"] | change)])
        with self.assertRaises(ValueError):
            compile_targets(site, dict(items=[row, row]), [node])
        with self.assertRaises(ValueError):
            compile_targets(site, dict(items=[row]), [dict(node, status={"kubernetesNodeUID": mid})])
