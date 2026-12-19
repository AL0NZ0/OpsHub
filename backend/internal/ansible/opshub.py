"""Ansible stdout callback. Emit only the fields displayed in OpsHub."""
import json
import re
from ansible.plugins.callback import CallbackBase


def module_reason(result):
    """Classify nested failures without exposing module arguments or remote output."""
    if not isinstance(result, dict) or result.get("_ansible_no_log") or "censored" in result:
        return "no_log"
    detail = "\n".join(str(result.get(k, ""))[:8192] for k in
                       ("msg", "module_stderr", "module_stdout", "stderr", "exception"))
    required = re.search(r"requires Python (\d{1,2}\.\d{1,2}) or newer", detail, re.I)
    if required:
        current = re.search(r"Current version:\s*(\d{1,2}\.\d{1,2}(?:\.\d{1,3})?)", detail, re.I)
        return "目标机需要 Python ≥ " + required[1] + ("，当前 " + current[1] if current else "")
    for pattern, reason in (
        (r"missing sudo password|password is required|incorrect sudo password|missing become password", "sudo 提权需要密码或密码不正确"),
        (r"not in the sudoers|not allowed to execute|not allowed to run sudo", "目标用户没有相应 sudo 权限"),
        (r"python[\d.]*: (?:command )?not found|interpreter .*not found|python[\d.]*: No such file", "目标机找不到 Python 解释器"),
        (r"ModuleNotFoundError|ImportError", "目标机 Python 无法导入依赖"),
        (r"SyntaxError", "Python 语法错误，请检查解释器版本"),
        (r"permission denied", "目标机拒绝访问，请检查执行权限"),
        (r"no space left on device", "目标机磁盘空间或 inode 耗尽"),
        (r"timed out|timeout", "模块执行超时"),
    ):
        if re.search(pattern, detail, re.I):
            return reason
    rc = result.get("rc")
    return "模块执行失败" + (f"（rc={rc}）" if type(rc) is int else "")


def failure_message(data):
    failed = data.get("failed_modules")
    if not isinstance(failed, dict) or not failed:
        return str(data.get("msg", ""))[:1000]
    summaries = []
    for name, result in failed.items():
        module = name if re.fullmatch(r"[a-zA-Z0-9_.]{1,128}", name) else "module"
        summaries.append(f"{module}：{module_reason(result)}")
        if len(summaries) == 5:
            break
    return "；".join(summaries)[:1000]


class CallbackModule(CallbackBase):
    CALLBACK_VERSION = 2.0
    CALLBACK_TYPE = "stdout"
    CALLBACK_NAME = "opshub"

    def emit(self, **fields):
        print("OPSHUB " + json.dumps(fields, ensure_ascii=False), flush=True)

    def v2_playbook_on_play_start(self, play):
        self.emit(status="play", task=play.get_name()[:200])

    def v2_playbook_on_task_start(self, task, is_conditional):
        self.emit(status="task", task=task.get_name()[:200] if not task.no_log else "no_log")

    def event(self, result, status):
        data = result._result
        hidden = data.get("_ansible_no_log") or result._task.no_log or "censored" in data
        message = ""
        if hidden:
            message = "no_log"
        elif status in ("failed", "ignored", "unreachable"):
            message = failure_message(data)
        elif result._task.action.split(".")[-1] in ("debug", "assert"):
            message = str(data.get("msg", ""))[:1000]
        self.emit(status=status, host=result._host.get_name(),
                  task="no_log" if hidden else result._task.get_name()[:200], message=message)

    def v2_runner_on_ok(self, result):
        self.event(result, "changed" if result._result.get("changed") else "ok")

    def v2_runner_on_failed(self, result, ignore_errors=False):
        self.event(result, "ignored" if ignore_errors else "failed")

    def v2_runner_on_unreachable(self, result):
        self.event(result, "unreachable")

    def v2_runner_on_skipped(self, result):
        self.event(result, "skipped")

    def v2_playbook_on_stats(self, stats):
        hosts = {}
        for host in stats.processed:
            row = stats.summarize(host)
            hosts[host] = dict(ok=row["ok"], changed=row["changed"], failed=row["failures"],
                               unreachable=row["unreachable"], skipped=row["skipped"],
                               rescued=row.get("rescued", 0), ignored=row.get("ignored", 0))
        self.emit(status="recap", hosts=hosts)
