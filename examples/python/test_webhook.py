import unittest

from webhook import verify

BODY = b'{"id":"evt_1","type":"message.received"}'
SIG = "sha256=2dccc0465d8065117a2e2df55e8b29ec4b3f4300bf7948cbe18edff65dce941f"


class VerifyTest(unittest.TestCase):
    def check(self, secret="whsec_prueba", ts="1765389731", sig=SIG, body=BODY, now=1765389731):
        return verify(secret, ts, sig, body, now)

    def test_vector(self):  # el de docs/api.md
        self.assertTrue(self.check())
        self.assertTrue(self.check(now=1765389731 + 300))

    def test_rejects(self):
        for bad in ({"secret": "x"}, {"ts": "1765389732"}, {"ts": None}, {"ts": "x"}, {"sig": None}, {"sig": "ñ"},
                    {"body": BODY + b" "}, {"now": 1765389731 + 301}, {"now": 1765389731 - 301}):
            self.assertFalse(self.check(**bad), bad)


if __name__ == "__main__":
    unittest.main()
