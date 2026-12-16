package github

import (
	"context"
	"net/http"
)

type variableJSON struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

func (r *rest) GetVariable(ctx context.Context, owner, name, variable string) (string, bool, error) {
	target := r.url("repos", owner, name, "actions", "variables", variable)
	reply, err := r.send(ctx, http.MethodGet, target, jsonMedia, nil)
	if err != nil {
		return "", false, err
	}
	if reply.status == http.StatusNotFound {
		return "", false, nil
	}
	if !reply.ok() {
		return "", false, r.fail(reply, owner+"/"+name)
	}
	var found variableJSON
	if err := decode(reply, http.MethodGet, target, &found); err != nil {
		return "", false, err
	}
	return found.Value, true, nil
}

// SetVariable updates the variable, and creates it when the update finds
// none.
func (r *rest) SetVariable(ctx context.Context, owner, name, variable, value string) error {
	body := variableJSON{Name: variable, Value: value}
	reply, err := r.send(ctx, http.MethodPatch, r.url("repos", owner, name, "actions", "variables", variable), jsonMedia, body)
	if err != nil {
		return err
	}
	if reply.ok() {
		return nil
	}
	if reply.status != http.StatusNotFound {
		return r.fail(reply, owner+"/"+name)
	}
	return r.call(ctx, http.MethodPost, r.url("repos", owner, name, "actions", "variables"), owner+"/"+name, body, nil)
}

func (r *rest) DeleteVariable(ctx context.Context, owner, name, variable string) error {
	reply, err := r.send(ctx, http.MethodDelete, r.url("repos", owner, name, "actions", "variables", variable), jsonMedia, nil)
	if err != nil {
		return err
	}
	if reply.ok() || reply.status == http.StatusNotFound {
		return nil
	}
	return r.fail(reply, owner+"/"+name)
}
