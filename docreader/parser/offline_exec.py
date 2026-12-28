"""Minimal child process wrapper. Install the network policy before exec."""
import ctypes
import errno
import os
import socket
import sys
from pathlib import Path


def offline_command(command: list[str]) -> list[str]:
    if sys.platform == "linux":
        return [sys.executable, "-I", "-S", str(Path(__file__).resolve()), *command]
    if sys.platform == "darwin" and os.path.isfile("/usr/bin/sandbox-exec"):
        return ["/usr/bin/sandbox-exec", "-p", "(version 1)(allow default)(deny network*)", *command]
    raise RuntimeError("Offline document conversion is unavailable on this platform")


def _restrict_network() -> None:
    # Keep local UNIX sockets used by LibreOffice. Deny other socket families.
    class Comparison(ctypes.Structure):
        _fields_ = [("arg", ctypes.c_uint), ("op", ctypes.c_int),
                    ("a", ctypes.c_uint64), ("b", ctypes.c_uint64)]

    lib = ctypes.CDLL("libseccomp.so.2")
    lib.seccomp_init.restype = ctypes.c_void_p
    lib.seccomp_rule_add_array.argtypes = [ctypes.c_void_p, ctypes.c_uint32,
        ctypes.c_int, ctypes.c_uint, ctypes.POINTER(Comparison)]
    lib.seccomp_load.argtypes = [ctypes.c_void_p]
    lib.seccomp_release.argtypes = [ctypes.c_void_p]
    ctx = lib.seccomp_init(0x7fff0000)  # SCMP_ACT_ALLOW
    if not ctx:
        raise RuntimeError("Cannot initialize offline execution")
    try:
        deny = 0x00050000 | errno.EPERM
        different_family = Comparison(0, 1, socket.AF_UNIX, 0)  # SCMP_CMP_NE
        for syscall in (b"socket", b"io_uring_setup"):
            number = lib.seccomp_syscall_resolve_name(syscall)
            rule = ctypes.byref(different_family) if syscall == b"socket" else None
            if number < 0 or lib.seccomp_rule_add_array(ctx, deny, number, int(rule is not None), rule):
                raise RuntimeError("Cannot configure offline execution")
        if lib.seccomp_load(ctx):
            raise RuntimeError("Cannot activate offline execution")
    finally:
        lib.seccomp_release(ctx)


if __name__ == "__main__":
    _restrict_network()
    os.execvp(sys.argv[1], sys.argv[1:])
