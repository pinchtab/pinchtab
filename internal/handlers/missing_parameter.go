package handlers

import (
	"errors"
	"net/http"

	"github.com/pinchtab/pinchtab/internal/httpx"
)

const CodeMissingParameter = "missing_parameter"

type missingParameterError struct {
	parameter    string
	alternatives string
	hint         string
}

func missingParameter(parameter string) *missingParameterError {
	return &missingParameterError{parameter: parameter}
}

func (e *missingParameterError) or(alternatives string) *missingParameterError {
	e.alternatives = alternatives
	return e
}

func (e *missingParameterError) withHint(hint string) *missingParameterError {
	e.hint = hint
	return e
}

func (e *missingParameterError) Error() string {
	message := e.parameter
	if e.alternatives != "" {
		message += " (or " + e.alternatives + ")"
	}
	message += " is required"
	if e.hint != "" {
		message += ": " + e.hint
	}
	return message
}

func (e *missingParameterError) details() map[string]any {
	return map[string]any{"parameter": e.parameter}
}

func respondMissingParameter(w http.ResponseWriter, err *missingParameterError) {
	httpx.ErrorCode(w, http.StatusBadRequest, CodeMissingParameter, err.Error(), false, err.details())
}

func respondBadRequest(w http.ResponseWriter, err error) {
	if missing, ok := errors.AsType[*missingParameterError](err); ok {
		respondMissingParameter(w, missing)
		return
	}
	httpx.Error(w, http.StatusBadRequest, err)
}
