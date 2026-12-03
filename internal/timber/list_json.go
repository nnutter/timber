package timber

// ListJSONWorktree is one worktree in the list JSON output.
type ListJSONWorktree struct {
	Name        string                  `json:"name"`
	Repo        string                  `json:"repo"`
	Path        string                  `json:"path"`
	Upstream    string                  `json:"upstream"`
	Ahead       int                     `json:"ahead"`
	Behind      int                     `json:"behind"`
	Commit      string                  `json:"commit"`
	Clean       bool                    `json:"clean"`
	Merged      bool                    `json:"merged"`
	StatusError bool                    `json:"statusError"`
	TodoDone    *int                    `json:"todoDone,omitzero"`
	TodoTotal   *int                    `json:"todoTotal,omitzero"`
	PullRequest string                  `json:"pullRequest"`
	Review      *ListJSONReviewProgress `json:"review,omitzero"`
	InBatch     bool                    `json:"in_batch,omitzero"`
}

// ListJSONReviewProgress counts reviewed commits.
type ListJSONReviewProgress struct {
	Approved int `json:"approved"`
	Total    int `json:"total"`
}

func worktreesToListJSON(worktrees []managedWorktree, batches bool) []ListJSONWorktree {
	records := make([]ListJSONWorktree, 0, len(worktrees))
	for _, worktree := range worktrees {
		record := ListJSONWorktree{
			Name:        worktree.Name,
			Repo:        worktree.Repo,
			Path:        worktree.Path,
			Upstream:    worktree.ListStatus.Upstream,
			Ahead:       worktree.ListStatus.Ahead,
			Behind:      worktree.ListStatus.Behind,
			Commit:      worktree.CommitHash,
			Clean:       worktree.Clean,
			Merged:      worktree.Merged,
			StatusError: worktree.ListError,
			PullRequest: worktree.PullRequest,
			InBatch:     batches,
		}
		record.TodoDone = new(worktree.Todo.Done)
		record.TodoTotal = new(worktree.Todo.Total)
		if worktree.Review != nil {
			record.Review = &ListJSONReviewProgress{
				Approved: worktree.Review.Approved,
				Total:    worktree.Review.Total,
			}
		}
		records = append(records, record)
	}
	return records
}
