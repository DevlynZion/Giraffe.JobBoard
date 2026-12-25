package catalogue

import (
	"bytes"
	"encoding/json"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

func CheckEntry(key, name, detect string) error {
	if err := validKey(key); err != nil {
		return err
	}
	if err := validName(name); err != nil {
		return err
	}
	if detect == "" {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(detect)))
	dec.DisallowUnknownFields()
	var signs Signs
	if err := dec.Decode(&signs); err != nil {
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: "detect", Reason: "must be a JSON object with lists of signs"})
	}
	_, err := encodeSigns(signs)
	return err
}
