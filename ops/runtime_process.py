"""Native ownership primitives. Never signal a PID read from disk."""
import ctypes
import os
from pathlib import Path
import sys


def identity(pid):
    if not isinstance(pid, int) or not 0 < pid <= 2147483647:
        raise ValueError("Invalid runtime PID")
    if os.name == "nt":
        from ctypes import wintypes as w
        k = ctypes.WinDLL("kernel32", use_last_error=True)
        k.OpenProcess.restype = w.HANDLE
        handle = k.OpenProcess(0x1000, False, pid)  # QUERY_LIMITED_INFORMATION
        if not handle:
            if ctypes.get_last_error() == 87:
                return None
            raise RuntimeError("Cannot verify Windows process identity")
        h = w.HANDLE(handle)
        try:
            ticks = [ctypes.c_uint64() for _ in range(4)]
            if not k.GetProcessTimes(h, *(ctypes.byref(t) for t in ticks)):
                raise RuntimeError("Cannot verify process creation time")
            if ticks[1].value:
                return None
            path = ctypes.create_unicode_buffer(32768)
            size = w.DWORD(len(path))
            if not k.QueryFullProcessImageNameW(h, 0, path, ctypes.byref(size)):
                raise RuntimeError("Cannot verify executable")
            exe, birth = path.value, ticks[0].value
        finally:
            k.CloseHandle(h)
    elif sys.platform.startswith("linux"):
        proc = Path("/proc") / str(pid)
        try:
            fields = (proc / "stat").read_text().rsplit(")", 1)[1].split()
            if fields[0] == "Z":
                return None
            exe, birth = os.readlink(proc / "exe"), int(fields[19])
        except (FileNotFoundError, ProcessLookupError):
            return None
    else:
        raise RuntimeError("Native supervision requires Windows or Linux")
    return {"pid": pid, "exe": os.path.normcase(os.path.realpath(exe)), "birth": birth}


def contain_tree():
    """Join a private Windows job before creating any children. Last handle dies with us."""
    if os.name != "nt":
        return
    from ctypes import wintypes as w
    size = ctypes.c_size_t
    wide = ctypes.c_int64

    class Basic(ctypes.Structure):
        _fields_ = [("user", wide), ("job", wide), ("flags", w.DWORD),
                    ("minimum", size), ("maximum", size), ("active", w.DWORD),
                    ("affinity", size), ("priority", w.DWORD), ("schedule", w.DWORD)]

    class Limits(ctypes.Structure):
        _fields_ = [("basic", Basic), ("io", wide * 6), ("memory", size * 4)]

    k = ctypes.WinDLL("kernel32", use_last_error=True)
    k.CreateJobObjectW.restype = w.HANDLE
    h = w.HANDLE(k.CreateJobObjectW(None, None))
    limits = Limits()
    limits.basic.flags = 0x2000  # JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
    if not h or not k.SetInformationJobObject(h, 9, ctypes.byref(limits), ctypes.sizeof(limits)):
        raise RuntimeError("Cannot create private Windows Job Object")
    if not k.AssignProcessToJobObject(h, w.HANDLE(-1)):
        raise RuntimeError("Cannot secure the Windows process tree")
    # The kernel closes this non-inheritable handle only on supervisor exit.


def child_command(command, env):
    if os.name == "nt":
        if command[0].lower().endswith("python.exe"):
            # Bypass the venv redirector so Popen owns the interpreter, not a launcher.
            env["__PYVENV_LAUNCHER__"] = command[0]
            return [sys._base_executable, *command[1:]]
        return command
    return [sys.executable, "-I", str(Path(__file__).resolve()), str(os.getpid()), *command]


if __name__ == "__main__":
    # Single-threaded Linux trampoline. Do not use preexec_fn in a threaded supervisor.
    import signal
    if ctypes.CDLL(None).prctl(1, signal.SIGTERM, 0, 0, 0) or os.getppid() != int(sys.argv[1]):
        sys.exit(1)
    os.execv(sys.argv[2], sys.argv[2:])
