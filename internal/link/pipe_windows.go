package link

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// Ask sends one request to the service and reads its answer.
func Ask(r Request, out any) error {
	name, _ := windows.UTF16PtrFromString(PipeName)
	var h windows.Handle
	var err error
	for i := 0; ; i++ {
		// Identification only: the other side may see who we are, but can't act as us.
		h, err = windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
			windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
		if err == nil {
			break
		}
		if i == 20 || (err != windows.ERROR_PIPE_BUSY && err != windows.ERROR_FILE_NOT_FOUND) || (err == windows.ERROR_FILE_NOT_FOUND && i > 3) {
			return errors.New("PCWatch isn't running")
		}
		time.Sleep(50 * time.Millisecond)
	}
	f := os.NewFile(uintptr(h), "pipe")
	defer f.Close()
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		return err
	}
	ans, err := io.ReadAll(io.LimitReader(f, 32<<20))
	if len(ans) == 0 {
		return errors.Join(errors.New("PCWatch didn't answer"), err)
	}
	var w struct {
		Error string          `json:"error"`
		Data  json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(ans, &w); err != nil {
		return err
	}
	if w.Error != "" {
		return errors.New(w.Error)
	}
	return json.Unmarshal(w.Data, out)
}
