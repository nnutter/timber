package foreach

import (
	"slices"

	"github.com/nnutter/timber/internal/timber"
)

// DefaultConcurrency is the default maximum number of active commands or agents.
const DefaultConcurrency = 4

type queuedItem struct {
	member timber.WorktreeRef
	task   Task
}

func (q queuedItem) isAgent() bool { return q.task.Agent != "" }

func activeJobs(jobs []job, agent bool) int {
	var count int
	for _, item := range jobs {
		if item.done {
			continue
		}
		if item.agent == agent {
			count++
		}
	}
	return count
}

func availableSlots(jobs []job, limit int, agent bool) int {
	if limit <= 0 {
		return -1
	}
	return max(0, limit-activeJobs(jobs, agent))
}

func splitWave(targets []timber.WorktreeRef, task Task, jobs []job, limit int) ([]timber.WorktreeRef, []queuedItem) {
	slots := availableSlots(jobs, limit, task.Agent != "")
	take := len(targets)
	if slots >= 0 {
		take = min(slots, take)
	}
	ready := targets[:take]
	if take == len(targets) {
		return ready, nil
	}
	queued := make([]queuedItem, 0, len(targets)-take)
	for _, member := range targets[take:] {
		queued = append(queued, queuedItem{member: member, task: task})
	}
	return ready, queued
}

func popQueuedWave(queue []queuedItem, jobs []job, limit int) ([]timber.WorktreeRef, Task, []queuedItem) {
	for _, agent := range []bool{false, true} {
		slots := availableSlots(jobs, limit, agent)
		if slots == 0 {
			continue
		}
		members, task, remaining := takeLaneWave(queue, agent, slots)
		if len(members) > 0 {
			return members, task, remaining
		}
	}
	return nil, Task{}, queue
}

func takeLaneWave(queue []queuedItem, agent bool, slots int) ([]timber.WorktreeRef, Task, []queuedItem) {
	var task Task
	var members []timber.WorktreeRef
	var remaining []queuedItem
	for _, item := range queue {
		if item.isAgent() != agent {
			remaining = append(remaining, item)
			continue
		}
		if len(members) == 0 {
			task = item.task
		}
		if canJoinWave(len(members), slots, item.task, task) {
			members = append(members, item.member)
			continue
		}
		remaining = append(remaining, item)
	}
	return members, task, remaining
}

func canJoinWave(taken, slots int, candidate, waveTask Task) bool {
	if slots >= 0 {
		if taken >= slots {
			return false
		}
	}
	return sameTask(candidate, waveTask)
}

func sameTask(a, b Task) bool {
	if a.Agent != b.Agent {
		return false
	}
	if a.Prompt != b.Prompt {
		return false
	}
	if a.Shell != b.Shell {
		return false
	}
	return slices.Equal(a.Arguments, b.Arguments)
}

func hasQueuedItem(items []queuedItem, repo string, agent bool) bool {
	for _, item := range items {
		if item.member.Repo != repo {
			continue
		}
		if item.isAgent() == agent {
			return true
		}
	}
	return false
}

func queuedTargets(items []queuedItem, targets []timber.WorktreeRef, agent bool) bool {
	for _, target := range targets {
		if hasQueuedItem(items, target.Repo, agent) {
			return true
		}
	}
	return false
}

func failedWaveJobs(members []timber.WorktreeRef, task Task, err error) []job {
	jobs := make([]job, 0, len(members))
	for _, member := range members {
		jobs = append(jobs, job{
			repo:  member.Repo,
			agent: task.Agent != "",
			done:  true,
			err:   err,
		})
	}
	return jobs
}
