package list

import (
	"encoding/json/v2"
	"fmt"
	"io"

	"github.com/nnutter/timber/internal/timber/repo"
)

// repoJSONTodo counts one repository's TODO items.
type repoJSONTodo struct {
	Done  int `json:"done"`
	Total int `json:"total"`
}

// repoJSON is one registered repository in the list JSON output.
type repoJSON struct {
	Name   string       `json:"name"`
	Alias  string       `json:"alias"`
	Origin string       `json:"origin"`
	Todo   repoJSONTodo `json:"todo"`
}

// ReportJSON writes the registered repositories as a JSON array.
func ReportJSON(stdout io.Writer, repos []repo.Repo) error {
	records := make([]repoJSON, 0, len(repos))
	for _, repository := range repos {
		records = append(records, repoJSON{
			Name:   repository.Name,
			Alias:  repository.Alias,
			Origin: repository.Origin,
			Todo:   repoJSONTodo{Done: repository.Todo.Done, Total: repository.Todo.Total},
		})
	}
	output, err := json.Marshal(records)
	if err != nil {
		return fmt.Errorf("encode repositories as JSON: %w", err)
	}
	_, err = fmt.Fprintln(stdout, string(output))
	return err
}
