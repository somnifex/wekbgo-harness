"""Offline Office conversion with per-job profiles and process group cleanup."""
import logging
import os
import shutil
import signal
import subprocess
import tempfile
import time
from pathlib import Path
from typing import Optional

from .archive_limits import read_office_output
from .offline_exec import offline_command

logger = logging.getLogger(__name__)


class SandboxExecutor:
    def __init__(self, default_timeout: int = 60):
        self.default_timeout = default_timeout

    def execute_in_sandbox(self, cmd: list[str]) -> tuple:
        with tempfile.TemporaryDirectory(prefix="wekbgo-convert-") as home:
            env = {"PATH": os.defpath, "HOME": home, "TMPDIR": home, "LANG": "C.UTF-8",
                   "SAL_USE_VCLPLUGIN": "svp", "XDG_CACHE_HOME": home}
            return self._run(offline_command(cmd), env)

    def _run(self, cmd, env) -> tuple:
        is_posix = os.name == "posix"
        process = subprocess.Popen(
            cmd,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            env=env,
            # On POSIX, start a fresh group so a timed-out command can be
            # terminated together with children it spawned (e.g. soffice.bin).
            start_new_session=is_posix,
        )
        # On POSIX start_new_session makes the direct child the group leader, so
        # retain this ID even if the direct child exits before cleanup starts.
        process_group_id = process.pid if is_posix else None

        try:
            stdout, stderr = process.communicate(timeout=self.default_timeout)
            return stdout, stderr, process.returncode
        except subprocess.TimeoutExpired:
            # Terminate the POSIX process group (or the direct child elsewhere),
            # then reap with a bounded wait. Do not drain pipes here:
            # communicate() waits for EOF and can hang if a descendant left
            # the group (setsid) or otherwise kept a PIPE writer open.
            try:
                self._kill_timed_out_command(process, process_group_id)
            finally:
                self._reap_timed_out_process(process)
            raise RuntimeError(
                f"Command execution timeout after {self.default_timeout} seconds"
            )

    def _kill_timed_out_command(
        self, process: subprocess.Popen, process_group_id: Optional[int]
    ) -> None:
        if process_group_id is None:
            try:
                process.kill()
            except OSError:
                pass
            return

        self._signal_process_group(process_group_id, signal.SIGTERM)
        grace_period = 0.5
        grace_deadline = time.monotonic() + grace_period
        try:
            process.wait(timeout=grace_period)
        except subprocess.TimeoutExpired:
            pass
        remaining_grace_period = grace_deadline - time.monotonic()
        if remaining_grace_period > 0:
            time.sleep(remaining_grace_period)
        # The direct child can exit after SIGTERM while a descendant
        # ignores it. Always finish the grace period with SIGKILL.
        self._signal_process_group(process_group_id, signal.SIGKILL)

    @staticmethod
    def _signal_process_group(process_group_id: int, sig: int) -> None:
        try:
            os.killpg(process_group_id, sig)
        except OSError:
            pass

    @staticmethod
    def _reap_timed_out_process(
        process: subprocess.Popen, timeout: float = 1.0
    ) -> None:
        try:
            process.wait(timeout=timeout)
        except subprocess.TimeoutExpired:
            try:
                process.kill()
            except OSError:
                pass
            try:
                process.wait(timeout=timeout)
            except subprocess.TimeoutExpired:
                logger.warning(
                    "Timed-out command pid=%s did not exit after SIGKILL",
                    process.pid,
                )
        finally:
            for pipe in (process.stdout, process.stderr):
                if pipe is not None:
                    try:
                        pipe.close()
                    except OSError:
                        pass


def find_soffice() -> Optional[str]:
    return shutil.which("soffice") or shutil.which("/Applications/LibreOffice.app/Contents/MacOS/soffice")


def convert_office(content: bytes, suffix: str, target: str, timeout: int = 120) -> bytes | None:
    binary = find_soffice()
    if not binary:
        return None
    with tempfile.TemporaryDirectory(prefix="wekbgo-office-") as folder:
        work = Path(folder)
        source = work / ("input" + suffix)
        source.write_bytes(content)
        command = [binary, "--headless", "--norestore", "--nodefault", "--nolockcheck",
                   "-env:UserInstallation=" + (work / "profile").as_uri(),
                   "--convert-to", target, "--outdir", folder, str(source)]
        _, _, status = SandboxExecutor(timeout).execute_in_sandbox(command)
        output = work / ("input." + target)
        if status or not output.is_file() or output.is_symlink():
            logger.warning("Failed to convert %s to %s (exit %d)", suffix, target, status)
            return None
        return read_office_output(output)
