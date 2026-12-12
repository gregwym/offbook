import unittest

from release_version import release_version


class ReleaseVersionTest(unittest.TestCase):
    def test_feature_or_docs(self):
        self.assertEqual(release_version(("0.25.5",) * 2, ("0.25.5",) * 2), "")

    def test_hotfix_and_batch(self):
        for new in ("0.25.6", "0.25.10", "0.26.0", "1.0.0"):
            with self.subTest(new=new):
                self.assertEqual(release_version(("0.25.5",) * 2, (new,) * 2), new)

    def test_reject_unsafe_changes(self):
        for pair in [
            ("0.25.5", "0.25.6"), ("0.25.6", "0.25.5"), ("0.26.0", "0.25.6"),
            ("0.25.4",) * 2, ("0.24.99",) * 2, ("0.26.0-rc",) * 2,
            ("0.26.00",) * 2, (None, None),
        ]:
            with self.subTest(pair=pair), self.assertRaises(ValueError):
                release_version(("0.25.5",) * 2, pair)

    def test_mismatched_base(self):
        with self.assertRaises(ValueError):
            release_version(("0.25.4", "0.25.5"), ("0.26.0",) * 2)


if __name__ == "__main__":
    unittest.main()
