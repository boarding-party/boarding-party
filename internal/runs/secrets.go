package runs

import (
	"fmt"

	"github.com/boarding-party/boardingparty/internal/project"
	"github.com/boarding-party/boardingparty/internal/store"
)

// Secrets returns what an active run's browser swaps in for the words the
// agent types, and what the director swaps out of the run's uploads
// (project.Secrets). Only the browser launcher fetches these; the agent's
// assignment carries the words instead.
func (s *Service) Secrets(token string) (map[string]string, error) {
	r, p, err := s.activeProject(token)
	if err != nil {
		return nil, err
	}
	return p.Secrets(r.Persona), nil
}

// BrowserSecrets returns what the run's browser launcher fetches: the run's
// secrets by name, and under "httpCredentials" the answer to the site's
// basic auth (project.HTTPCredentials) when the project has one.
func (s *Service) BrowserSecrets(token string) (map[string]any, error) {
	r, p, err := s.activeProject(token)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	for k, v := range p.Secrets(r.Persona) {
		out[k] = v
	}
	if c := p.HTTPCredentials(); c != nil {
		out["httpCredentials"] = c
	}
	return out, nil
}

// activeProject returns the active run with token and the project.
func (s *Service) activeProject(token string) (store.Run, project.Project, error) {
	r, err := s.Active(token)
	if err != nil {
		return store.Run{}, project.Project{}, err
	}
	p, err := s.Store.Project()
	if err != nil {
		return store.Run{}, project.Project{}, fmt.Errorf("load project: %w", err)
	}
	return r, p, nil
}
