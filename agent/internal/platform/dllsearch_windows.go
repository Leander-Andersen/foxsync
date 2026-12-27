package platform

import "golang.org/x/sys/windows"

// SystemDLLsOnly makes the system folder the only place a DLL is looked for when nothing else is said (by us or by a
// library of Windows), also for the DLLs such a DLL needs: a setup file runs from Downloads, where anything can lie
// beside it. It does not reach the DLLs in a program's import table, which are loaded before main (ours names only
// kernel32.dll, a known DLL of Windows), nor a load that gives its own search flags or a full path.
// https://learn.microsoft.com/windows/win32/api/libloaderapi/nf-libloaderapi-setdefaultdlldirectories
func SystemDLLsOnly() { _ = windows.SetDefaultDllDirectories(windows.LOAD_LIBRARY_SEARCH_SYSTEM32) }
