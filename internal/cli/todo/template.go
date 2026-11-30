package todo

import (
	_ "embed"
	"errors"
	"os"
)

//go:embed template.md
var todoTemplate string

func initializeTodoFile(path string) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDONLY, 0o644)
	if err != nil {
		return err
	}
	info, err := file.Stat()
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if info.Size() != 0 {
		return nil
	}
	file, err = os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = file.WriteString(todoTemplate)
	return errors.Join(err, file.Close())
}
