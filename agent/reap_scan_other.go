//go:build !darwin

package agent

func scanHostProcesses(visit processVisitor) error {
	return scanProcFS(visit)
}
