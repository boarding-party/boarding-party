package runs

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/boarding-party/boardingparty/internal/project"
	"github.com/boarding-party/boardingparty/internal/store"
)

// Task limits.
const (
	MaxTaskText  = 1000
	MaxOpenTasks = 5
)

// AddLeadTask gives the project's built-in lead a task. The scheduler wakes
// the lead for it, one task at a time, within the budget.
func (s *Service) AddLeadTask(text, by string, now time.Time) (store.LeadTask, error) {
	text = strings.TrimSpace(store.Clip(text, MaxTaskText+1))
	switch {
	case text == "":
		return store.LeadTask{}, fmt.Errorf("%w: say what the lead should look at", ErrInvalid)
	case utf8.RuneCountInString(text) > MaxTaskText:
		return store.LeadTask{}, fmt.Errorf("%w: a task is at most %d characters", ErrInvalid, MaxTaskText)
	}
	p, err := s.Store.Project()
	if err != nil {
		return store.LeadTask{}, fmt.Errorf("%w: the project is not set up yet", ErrInvalid)
	}
	if pe, _, ok := p.Persona(project.BuiltinLead); !ok || !pe.IsBuiltinLead() {
		if len(p.Roles) == 0 {
			return store.LeadTask{}, fmt.Errorf("%w: the project is not set up yet", ErrInvalid)
		}
		return store.LeadTask{}, fmt.Errorf("%w: this project has its own role or persona called %s, so it has no lead to give tasks to; rename it", ErrInvalid, project.BuiltinLead)
	}
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	n, err := s.Store.OpenLeadTasks()
	if err != nil {
		return store.LeadTask{}, err
	}
	if n >= MaxOpenTasks {
		return store.LeadTask{}, fmt.Errorf("%w: %d tasks are already waiting; cancel one or let the lead finish", ErrInvalid, n)
	}
	return s.Store.AddLeadTask(text, store.Clip(by, 200), now)
}

// CancelLeadTask takes back an open task. A lead run already going for it
// finishes; nothing more starts for the task.
func (s *Service) CancelLeadTask(id int64, now time.Time) error {
	return s.Store.CloseLeadTask(id, store.TaskCancelled, "", now)
}
