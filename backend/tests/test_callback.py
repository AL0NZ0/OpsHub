"""Run with the Python interpreter from the Ansible environment."""
import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "internal" / "ansible"))
from opshub import failure_message


class Diagnostics(unittest.TestCase):
    def test_python_version(self):
        result = failure_message({"failed_modules": {"ansible.legacy.setup": {
            "msg": "Ansible requires Python 3.9 or newer on the target. Current version: 3.7.9",
            "module_stderr": "private text",
        }}})
        self.assertEqual(result, "ansible.legacy.setup：目标机需要 Python ≥ 3.9，当前 3.7.9")

    def test_no_log_and_fallback(self):
        entries = {"setup": {"_ansible_no_log": True, "msg": "SyntaxError"},
                   "other": {"module_stdout": "private text", "rc": 2},
                   "third": {"module_stderr": "sudo: a password is required"}}
        self.assertEqual(failure_message({"failed_modules": entries}),
                         "setup：no_log；other：模块执行失败（rc=2）；third：sudo 提权需要密码或密码不正确")
        self.assertEqual(failure_message({"msg": "planned failure"}), "planned failure")


if __name__ == "__main__":
    unittest.main()
