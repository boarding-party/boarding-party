package runs

import "fmt"

// Secrets returns what an active run's browser swaps in for the words the
// agent types: the password of the persona's owner login, if it has one
// (project.Secrets). Only the browser launcher fetches these; the agent's
// assignment carries the words instead.
func (s *Service) Secrets(token string) (map[string]string, error) {
	r, err := s.Active(token)
	if err != nil {
		return nil, err
	}
	p, err := s.Store.Project()
	if err != nil {
		return nil, fmt.Errorf("load project: %w", err)
	}
	return p.Secrets(r.Persona), nil
}
