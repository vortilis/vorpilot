// cloud_cli_windows.go — the process tree of a cloud CLI run on Windows: a Job
// Object that kills every process in it when it closes.
//
// gcloud and az are .cmd shims: cmd.exe starts python, which does the work.
// Killing the one process Go started would leave python running, so the run
// gets a job, and the job has to hold the process before it can start a
// child: it is created suspended (CREATE_SUSPENDED), assigned, then its
// threads are resumed. CREATE_NO_WINDOW gives it an invisible console: the
// app has none, and Windows would open a window per run.
//
// A sign-in that finished keeps the job's processes (the browser the CLI
// opened): the kill-on-close limit is lifted before the handle is closed.
// Cancel and timeout terminate the job.
package backend

import (
	"errors"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// cloudProcess is a started run's job.
type cloudProcess struct {
	job windows.Handle
}

// startCloudProcess starts cmd suspended, puts it in a kill-on-close job and
// lets it run; cmd's context ending terminates the job.
func startCloudProcess(cmd *exec.Cmd) (*cloudProcess, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	if err := setJobLimits(job, windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE); err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_SUSPENDED}
	cmd.Cancel = func() error { return windows.TerminateJobObject(job, 1) }
	if err := cmd.Start(); err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	if err := assignAndResume(job, uint32(cmd.Process.Pid)); err != nil {
		// Never ran: kill it and reap it, so nothing is left behind.
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = windows.CloseHandle(job)
		return nil, err
	}
	return &cloudProcess{job: job}, nil
}

// finish closes the job, which kills what is left in it, unless keep.
func (p *cloudProcess) finish(keep bool) {
	if keep {
		_ = setJobLimits(p.job, 0)
	}
	_ = windows.CloseHandle(p.job)
}

// setJobLimits sets the job's limit flags.
func setJobLimits(job windows.Handle, flags uint32) error {
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: flags},
	}
	_, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	return err
}

// assignAndResume puts process pid in job and resumes its threads.
func assignAndResume(job windows.Handle, pid uint32) error {
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(process) }()
	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		return err
	}
	return resumeThreads(pid)
}

// errNoThreadResumed: the suspended process had no thread to resume.
var errNoThreadResumed = errors.New("no thread of the process was resumed")

// resumeThreads resumes every thread of process pid (a suspended new process
// has one, its main thread).
func resumeThreads(pid uint32) error {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(snapshot) }()
	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	resumed := 0
	for err = windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID != pid {
			continue
		}
		if resumeThread(entry.ThreadID) == nil {
			resumed++
		}
	}
	if resumed == 0 {
		return errNoThreadResumed
	}
	return nil
}

func resumeThread(id uint32) error {
	thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, id)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(thread) }()
	_, err = windows.ResumeThread(thread)
	return err
}
