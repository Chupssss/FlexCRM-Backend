package customerror

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// DecodeObject reads one JSON object with a bounded body and known fields.
func DecodeObject[T any](w http.ResponseWriter, r *http.Request, dst *T) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	decoder.DisallowUnknownFields()
	var value *T
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	if value == nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		return errors.New("expected one JSON object")
	}
	*dst = *value
	return nil
}
