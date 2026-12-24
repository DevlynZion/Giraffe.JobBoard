// Package proc identifies and starts operating-system processes for the heartbeat helper.
// StartTime reads when a process started (GetProcessTimes on Windows, /proc/<pid>/stat field 22
// plus the boot time on Linux, sysctl kern.proc.pid on macOS), so Alive can tell the original
// process from a later one that reuses its process ID: a process counts as alive only while it is
// running and its start time is within StartTimeTolerance of the recorded one. Exited and zombie
// processes are not alive. On Linux the boot time moves when the system clock is set, so it is read
// once per process: later checks compare with the same base. Parent gives the parent process ID of the current process, the agent
// process that ran the CLI. SpawnDetached starts a program in its own session or process group,
// with standard input and output on the null device, no console window on Windows and the
// temporary directory as its working directory, so it outlives the process that started it.
// RunDetached starts one in the same way and waits for its exit code.
package proc
