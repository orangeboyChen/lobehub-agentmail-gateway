import unittest
from version import version


class VersionTest(unittest.TestCase):
    def test_bumps(self):
        tags = ["v1.9.9", "v1.10.0", "v2.0.0-beta"]
        self.assertEqual(version([], "", "patch"), "v0.0.1")
        self.assertEqual(version(tags, "", "minor"), "v1.11.0")
        self.assertEqual(version(tags, "", "major"), "v2.0.0")
        self.assertEqual(version(tags, "v2.1.2", ""), "v2.1.2")
        for invalid in ["v1.10.0", "v0.0.1", "v1.10.01", "invalid"]:
            with self.assertRaises(ValueError):
                version(tags, invalid, "")
