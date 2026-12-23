package approval

import "sync"

// jobsMaxKeys bounds Jobs: past this many it starts over, so a job may be
// recorded again and never goes unrecorded.
const jobsMaxKeys = 4096

// Jobs remembers which jobs' reads are on record (access.unanchored), so a job
// that runs seam a hundred times is one event for each fenced project it was
// answered, not a hundred: every one of those calls is a process of its own.
//
// A job is what the kernel's chain tells: a tree with no agent program in it
// is one by its top marked process (TreeOf), which stands above every call the
// job makes, or is the caller itself when nothing does. A process that
// detached itself from the agent that started it is a job of its own.
//
// It is kept in memory, one for both edges of a daemon: after a restart each
// job still running is recorded once more.
type Jobs struct {
	mu   sync.Mutex
	told map[jobRead]struct{}
}

type jobRead struct{ account, job, project string }

// first reports whether project's text is answered to the job for the first
// time, and remembers that it was. A nil Jobs remembers nothing.
func (j *Jobs) first(account, job, project string) bool {
	if j == nil {
		return true
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	k := jobRead{account, job, project}
	if _, told := j.told[k]; told {
		return false
	}
	if j.told == nil || len(j.told) >= jobsMaxKeys {
		j.told = map[jobRead]struct{}{}
	}
	j.told[k] = struct{}{}
	return true
}

// forget takes back what first remembered, for a report that could not be
// written: the job's next answer of project is its first again.
func (j *Jobs) forget(account, job, project string) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	delete(j.told, jobRead{account, job, project})
}
