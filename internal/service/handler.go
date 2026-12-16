package service

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/failure"
)

// server implements the API's operations; each answers a failure by
// returning a *failure.Error, which writeFailure serves as an envelope.
type server struct{ *Service }

var _ api.StrictServerInterface = server{}

// Handler serves the API. Every failure, including a bad parameter or an
// unknown path, is an ErrorEnvelope with its code's HTTP status.
func (s *Service) Handler() http.Handler {
	strict := api.NewStrictHandlerWithOptions(server{s}, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  s.writeInvalidRequest,
		ResponseErrorHandlerFunc: s.writeFailure,
	})
	mux := http.NewServeMux()
	mux.HandleFunc("/", writeUnknownPath)
	return api.HandlerWithOptions(strict, api.StdHTTPServerOptions{BaseRouter: mux, ErrorHandlerFunc: s.writeInvalidRequest})
}

func (s *Service) writeFailure(w http.ResponseWriter, r *http.Request, err error) {
	failed := failure.As(err)
	if failed.Code == failure.Internal {
		s.logger.Error("request failed", "method", r.Method, "path", r.URL.Path, "error", err)
	}
	writeEnvelope(w, failed)
}

func (s *Service) writeInvalidRequest(w http.ResponseWriter, r *http.Request, err error) {
	failed := failure.New(failure.InvalidArgument, "%s", err.Error())
	if parameter := invalidParameter(err); parameter != "" {
		failed.With("parameter", parameter)
	}
	writeEnvelope(w, failed)
}

// invalidParameter names the parameter the generated routing could not bind,
// or "" for a body that does not decode.
func invalidParameter(err error) string {
	var format *api.InvalidParamFormatError
	var required *api.RequiredParamError
	var tooMany *api.TooManyValuesForParamError
	switch {
	case errors.As(err, &format):
		return format.ParamName
	case errors.As(err, &required):
		return required.ParamName
	case errors.As(err, &tooMany):
		return tooMany.ParamName
	}
	return ""
}

func writeUnknownPath(w http.ResponseWriter, r *http.Request) {
	writeEnvelope(w, failure.New(failure.NotFound, "the API has no operation %s %s", r.Method, r.URL.Path).
		With("method", r.Method).With("path", r.URL.Path))
}

func writeEnvelope(w http.ResponseWriter, failed *failure.Error) {
	body, err := json.Marshal(failure.Envelope{Error: failed})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(failed.Code.HTTPStatus())
	w.Write(append(body, '\n'))
}
