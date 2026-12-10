import importlib.util
from pathlib import Path
import tempfile
import unittest

spec = importlib.util.spec_from_file_location("publication_audit", Path(__file__).resolve().parent / "publication_audit.py")
audit = importlib.util.module_from_spec(spec)
spec.loader.exec_module(audit)
inspect = audit.inspect


class PublicationTests(unittest.TestCase):
    def test_detects_private_artifacts_and_sensitive_text_without_returning_values(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            fixture = root / "fixture.txt"
            samples = (("-----BEGIN " + "PRIVATE KEY-----", "private-key material"),
                       ("/home/" + "example/checkout", "personal home path"),
                       ("sample" + "@" + "real-domain.net", "email address"))
            for content, label in samples:
                fixture.write_text(content)
                self.assertIn((1, label), inspect(fixture))
                self.assertNotIn(content, str(inspect(fixture)))
            for filename in ("accounts.sqlite3", "COMMON.LIN", "asset-cache.data"):
                artifact = root / filename
                artifact.write_bytes(b"fixture")
                self.assertEqual(inspect(artifact), [(0, "private/runtime artifact filename")])
            images = root / "docs" / "images"
            images.mkdir(parents=True)
            (images / "header.jpg").write_bytes(b"\xff\xd8\xff\xe0" + bytes(range(256)))
            self.assertEqual(inspect(images / "header.jpg"), [])
            (images / "header.png").write_bytes(b"\xff\xd8\xff\xe0" + bytes(range(256)))
            self.assertEqual(inspect(images / "header.png"), [(0, "image content does not match its extension")])
            (root / "header.jpg").write_bytes(b"\xff\xd8\xff\xe0" + bytes(range(256)))
            self.assertEqual(inspect(root / "header.jpg"), [(0, "unreadable or non-text artifact")])
            fixture.write_text("Use documentation address 192.0.2.10 and loopback 127.0.0.1.")
            self.assertEqual(inspect(fixture), [])
            fixture.write_text("A benchmarking address is 198.18.126.146.")
            self.assertEqual(inspect(fixture), [])
            fixture.write_text("A routable address is " + "198." + "20.0.1.")
            self.assertEqual(inspect(fixture), [(1, "non-example network address")])

    def test_rei_nation_exceptions_stay_narrow(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            code = root / "relay.go"
            code.write_text('netip.MustParsePrefix("100.64.0.0/10")')
            self.assertEqual(inspect(code), [], "a CIDR range is not a host")
            code.write_text('lan := "192.168.88.175"')
            self.assertEqual(inspect(code), [(1, "non-example network address")])
            test = root / "relay_test.go"
            test.write_text('lan := "192.168.88.175"')
            self.assertEqual(inspect(test), [], "tests may use private addresses")
            public = "8.8." + "8.8"
            test.write_text(f'"{public}"')
            self.assertEqual(inspect(test), [(1, "non-example network address")])
            test.write_text(f'"{public}" // publication-audit: public address')
            self.assertEqual(inspect(test), [])
            mail = root / "mail.txt"
            mail.write_text("help" + "@" + "example.com and bond" + "@" + "mi6.example")
            self.assertEqual(inspect(mail), [], "reserved example domains never deliver mail")
            mail.write_text("help" + "@" + "example.com and someone" + "@" + "real-domain.net")
            self.assertEqual(inspect(mail), [(1, "email address")])
            certs = root / "configs" / "tsfp-certs"
            certs.mkdir(parents=True)
            for name in ("fesl-key.pem", "other-key.pem"):
                (certs / name).write_text("-----BEGIN " + "PRIVATE KEY-----")
            self.assertEqual(inspect(certs / "fesl-key.pem", root), [])
            self.assertEqual(inspect(certs / "other-key.pem", root), [(0, "private/runtime artifact filename")])
            assets = root / "docs" / "assets"
            assets.mkdir(parents=True)
            (assets / "logo.png").write_bytes(b"\x89PNG\r\n\x1a\n" + bytes(16))
            self.assertEqual(inspect(assets / "logo.png"), [])
