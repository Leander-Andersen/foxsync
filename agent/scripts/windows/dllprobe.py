"""Does a setup file load DLLs that lie beside it? Copies of Windows' own DLLs, under their names, are put beside the
program; its window is opened, and every module it has loaded is read. One loaded from that folder could as well have
been anybody's file in Downloads. Nothing but copies of Microsoft's files is used. Run by setup.py, or by hand:

  python -I dllprobe.py <folder with the program> <program name>
"""
import ctypes, os, shutil, subprocess, sys, time
from ctypes import wintypes

# DLLs that the window, the dialog, the shell, the network and certificates are known to bring in
NAMES = """apphelp bcrypt clbcatq coremessaging crypt32 cryptbase cryptsp dbghelp dhcpcsvc dnsapi dwmapi edputil
fwpuclnt iertutil iphlpapi linkinfo msasn1 msimg32 mswsock ncrypt netapi32 ntmarta ntshrui oleacc powrprof profapi
propsys rasadhlp rsaenh secur32 shcore shfolder srvcli sspicli textinputframework textshaping urlmon userenv uxtheme
version winhttp winmm wintrust wintypes wldp windows.storage""".split()


def modules(pid):
    """The paths of the modules of a process."""
    k32 = ctypes.WinDLL("kernel32", use_last_error=True)
    k32.OpenProcess.restype = wintypes.HANDLE
    k32.OpenProcess.argtypes = [wintypes.DWORD, wintypes.BOOL, wintypes.DWORD]
    k32.K32EnumProcessModules.argtypes = [wintypes.HANDLE, ctypes.POINTER(wintypes.HMODULE), wintypes.DWORD,
                                          ctypes.POINTER(wintypes.DWORD)]
    k32.K32GetModuleFileNameExW.argtypes = [wintypes.HANDLE, wintypes.HMODULE, wintypes.LPWSTR, wintypes.DWORD]
    k32.CloseHandle.argtypes = [wintypes.HANDLE]
    h = k32.OpenProcess(0x0410, False, pid)   # query information, read memory
    if not h:
        raise ctypes.WinError(ctypes.get_last_error())
    mods, need = (wintypes.HMODULE * 1024)(), wintypes.DWORD()
    try:
        if not k32.K32EnumProcessModules(h, mods, ctypes.sizeof(mods), ctypes.byref(need)):
            raise ctypes.WinError(ctypes.get_last_error())
        out = []
        for m in mods[:need.value // ctypes.sizeof(wintypes.HMODULE)]:
            buf = ctypes.create_unicode_buffer(600)
            k32.K32GetModuleFileNameExW(h, m, buf, 600)
            out.append(buf.value)
        return out
    finally:
        k32.CloseHandle(h)


def probe(folder, program, env=None):
    """(modules loaded from folder, number of modules). The window is open for five seconds and then ended."""
    system = os.path.join(os.environ["SystemRoot"], "System32")
    put = []
    for n in NAMES:
        src, dst = os.path.join(system, n + ".dll"), os.path.join(folder, n + ".dll")
        if os.path.exists(src) and not os.path.exists(dst):
            shutil.copy(src, dst)
            put.append(dst)
    p = subprocess.Popen([os.path.join(folder, program)], env=env, stdin=subprocess.DEVNULL,
                         stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    try:
        time.sleep(5)
        if p.poll() is not None:
            return ["the program ended with %d before its modules were read" % p.returncode], 0
        all_ = modules(p.pid)
        here = os.path.normcase(folder) + os.sep
        return [m for m in all_ if os.path.normcase(m).startswith(here) and m.lower().endswith(".dll")], len(all_)
    finally:
        p.kill()
        p.wait()
        for f in put:
            for _ in range(20):
                try:
                    os.remove(f)
                    break
                except OSError:
                    time.sleep(0.5)


if __name__ == "__main__":
    loaded, count = probe(sys.argv[1], sys.argv[2])
    print("%d modules; from the program's folder: %s" % (count, ", ".join(os.path.basename(m) for m in loaded) or "none"))
    sys.exit(1 if loaded or not count else 0)
