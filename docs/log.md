# What WSL itself recorded

When WSL will not start, the console gives you one line and an error code.
WSL knows more than that. It records where in its own code it failed, by
source file, line and HRESULT, which settings it gave the VM, and what the
Linux side wrote to its kernel log, including a VM that went down with the
failure. It records all of that as trace events, and nothing keeps them: no
Event Log, no log file. They exist only if a trace was running when the
failure happened.

`wslkit log trace` runs one around the failing command.

```
wslkit log trace                         start the default distribution, traced
wslkit log trace -d Ubuntu               start this one
wslkit log trace -- wsl.exe --mount D:\data.vhdx --vhd
                                         trace any command
wslkit log trace --json                  the same, for a script or a bug report
wslkit log trace --keep wsl.etl          also keep the raw trace (unredacted)
wslkit log trace --all                   every event, not only the useful ones
```

## What it shows

A VM that would not start, here because `.wslconfig` names a kernel that is
not there:

```
the command exited 1; WSL recorded:

+ 0.000s  Error              src/windows/service/exe/WslCoreVm.cpp:219 hr=0x80040307 The custom kernel specified in C:\Users\<user>\.wslconfig was not found: 'C:\kernels\vmlinux'.
+ 0.000s  FailedToStartVm    error=-2147220729
+ 1.182s  CreateInstanceEnd  distroName=Ubuntu success=0 error=-2147220729 errorContext=2304 CreationTimeMs=1189
+ 1.185s  UserVisibleError   ErrorCode=Wsl/Service/CreateInstance/CreateVm/WSL_E_CUSTOM_KERNEL_NOT_FOUND

the VM was given:
  EnableDnsTunneling=1
  KernelPathSet=1
  MemorySizeBytes=34187276288
  NetworkingMode=Mirrored
  ...
```

The file and line are what turn an opaque `Wsl/Service/E_UNEXPECTED` into
something a search of [WSL's source](https://github.com/microsoft/WSL) can
answer. The settings are the ones WSL actually read, not what you meant to
write in `.wslconfig`.

A distribution whose start fails inside Linux, here one with nothing in it:

```
+ 0.000s  GuestLog           WSL (2 - init(broken)) ERROR: UtilCreateProcessAndWait:731: execv(/bin/mount) failed with 2
+ 0.002s  GuestLog           WSL (1 - init(broken)) ERROR: ConfigMountFsTab:2253: Processing /etc/fstab with mount -a failed.
+ 0.023s  CreateInstanceEnd  distroName=broken success=1 error=0 errorContext=0 CreationTimeMs=211
```

`success=1` says the Windows side did its part; the failure is in the
distribution. The guest log lines say what init could not do, which the
console's `getpwuid(0) failed` does not.

Only what a diagnosis reads is shown: WSL's own errors, the start's result,
and from the guest log WSL's `ERROR` lines, systemd units that failed and the
kernel giving up. The rest of a cold boot's kernel log, and an exception
`wsl.exe` records on every start that works, are left out; `--all` shows
everything.

## What it needs

An elevated console, or an account in the **Performance Log Users** group:
Windows lets nobody else start a trace session. wslkit never asks for
elevation itself; without either it says so and exits 2.

A distribution that is already running is not started again, so a trace of
`wsl -d <it>` records nothing new: `wsl --terminate` it first.

## What it reads

WSL's own providers, from its source: `Microsoft.Windows.Lxss.Manager` (the
service), `Microsoft.Windows.Subsystem.Lxss` (`wsl.exe`),
`Microsoft.Windows.Wslc`, and two more Microsoft's own log collector enables.
Microsoft's [`collect-wsl-logs.ps1`](https://github.com/microsoft/WSL/blob/master/diagnostics/collect-wsl-logs.ps1)
captures about 45 more, for Hyper-V storage and networking; use it when WSL's
maintainers ask for logs. The session is started with `logman` and decoded with
`tracerpt`, both part of Windows.

The output is redacted like the rest of wslkit: your profile path and machine
name are replaced. `--keep` saves the raw trace as it is, so look at it
before you attach it anywhere. Why it is built this way:
[the research note](https://github.com/wslkit/wslkit/blob/main/docs/research/2026-12-etw.md).
