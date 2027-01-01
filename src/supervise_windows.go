package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	execChildArg              = "--llama-trunk-exec-child"
	jobExtendedLimitInfoClass = 9
	jobLimitKillOnClose       = 0x2000
	processSetQuota           = 0x0100
)

var (
	kernel32           = syscall.NewLazyDLL("kernel32.dll")
	createJobObject    = kernel32.NewProc("CreateJobObjectW")
	setJobInformation  = kernel32.NewProc("SetInformationJobObject")
	assignProcessToJob = kernel32.NewProc("AssignProcessToJobObject")
)

// Matches the Win32 JOBOBJECT_EXTENDED_LIMIT_INFORMATION layout. Only
// LimitFlags is set, so the remaining accounting fields start at zero.
type jobExtendedLimitInfo struct {
	BasicLimits struct {
		PerProcessUserTimeLimit int64
		PerJobUserTimeLimit     int64
		LimitFlags              uint32
		MinimumWorkingSetSize   uintptr
		MaximumWorkingSetSize   uintptr
		ActiveProcessLimit      uint32
		Affinity                uintptr
		PriorityClass           uint32
		SchedulingClass         uint32
	}
	IOCounters            [6]uint64
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

func startExec(t execTarget, output io.Writer) (*managedProc, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	job, _, callErr := createJobObject.Call(0, 0)
	if job == 0 {
		return nil, fmt.Errorf("create process job: %w", callErr)
	}
	closeJob := sync.OnceFunc(func() { _ = syscall.CloseHandle(syscall.Handle(job)) })
	var limits jobExtendedLimitInfo
	limits.BasicLimits.LimitFlags = jobLimitKillOnClose
	if ok, _, err := setJobInformation.Call(job, jobExtendedLimitInfoClass,
		uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits)); ok == 0 {
		closeJob()
		return nil, fmt.Errorf("set process job limits: %w", err)
	}

	// The helper cannot launch the backend until it belongs to the job.
	// If the router dies before assignment, the pipe closes and it exits.
	gateRead, gateWrite, err := os.Pipe()
	if err != nil {
		closeJob()
		return nil, err
	}
	defer gateRead.Close()
	defer gateWrite.Close()
	mode := "direct"
	if t.shell {
		mode = "shell"
	}
	cmd := exec.Command(self, append([]string{execChildArg, mode}, t.args...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
	cmd.Stdin = gateRead
	cmd.Stdout, cmd.Stderr = output, output
	// Descendants may keep the log pipe open after the helper exits.
	cmd.WaitDelay = 250 * time.Millisecond
	if err := cmd.Start(); err != nil {
		closeJob()
		return nil, err
	}
	if err := joinJob(job, cmd.Process.Pid); err != nil {
		closeJob()
		_ = gateWrite.Close()
		_ = cmd.Wait()
		return nil, err
	}
	if _, err := gateWrite.Write([]byte{1}); err != nil {
		closeJob()
		_ = cmd.Wait()
		return nil, err
	}
	return &managedProc{cmd: cmd, stop: func(bool) { closeJob() }, release: closeJob}, nil
}

func joinJob(job uintptr, pid int) error {
	process, err := syscall.OpenProcess(processSetQuota|syscall.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("open exec process: %w", err)
	}
	defer syscall.CloseHandle(process)
	if ok, _, err := assignProcessToJob.Call(job, uintptr(process)); ok == 0 {
		return fmt.Errorf("assign exec process to job: %w", err)
	}
	return nil
}

// killStaleExec is a no-op on Windows: the job object with KillOnClose already
// tore the tree down when the previous router run exited, so no orphan exists.
func killStaleExec(t execTarget) bool { return false }

func runExecChild() {
	if len(os.Args) < 4 || os.Args[1] != execChildArg {
		return
	}
	var ready [1]byte
	if _, err := io.ReadFull(os.Stdin, ready[:]); err != nil || ready[0] != 1 {
		os.Exit(1)
	}
	_ = os.Stdin.Close()

	var cmd *exec.Cmd
	if os.Args[2] == "shell" {
		cmd = exec.Command("cmd.exe")
		// cmd.exe has its own command-line parser. /S strips the outer
		// quotes, preserving any quotes in the configured command itself.
		cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /D /S /C "` + os.Args[3] + `"`}
	} else {
		cmd = exec.Command(os.Args[3], os.Args[4:]...)
	}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			os.Exit(exit.ExitCode())
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}
