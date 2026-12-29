package agent

import "golang.org/x/sys/unix"

// scanHostProcesses visits every process through sysctl; darwin has no /proc.
// kern.procargs2 fails for another user's process (unless crux is root), and
// omits the environment of a code-signing restricted one.
func scanHostProcesses(visit processVisitor) error {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return err
	}
	for i := range procs {
		pid := int(procs[i].Proc.P_pid)
		buf, err := unix.SysctlRaw("kern.procargs2", pid)
		if err != nil {
			continue // exited, a zombie, or not ours to read
		}
		cmdline, environ, ok := parseProcArgs2(buf)
		if !ok {
			continue
		}
		visit(pid, cmdline, func() string { return environ })
	}
	return nil
}
