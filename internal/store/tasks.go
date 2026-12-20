package store

import (
	"database/sql"
	"errors"
	"time"
)

// Task states.
const (
	TaskOpen      = "open"
	TaskDone      = "done"      // the lead finished it
	TaskStopped   = "stopped"   // the director closed it: out of sessions
	TaskCancelled = "cancelled" // the owner took it back
)

// LeadTask is a task the owner gave the project's built-in lead.
type LeadTask struct {
	ID   int64  `json:"id"`
	Text string `json:"text"`
	// By is who gave it, as the board knows them; may be empty.
	By    string `json:"by,omitempty"`
	State string `json:"state"`
	// Summary is the lead's report when done, or why it was stopped.
	Summary string `json:"summary,omitempty"`
	// Sessions counts the lead runs started for the task.
	Sessions int       `json:"sessions"`
	Created  time.Time `json:"created"`
	Finished time.Time `json:"finished,omitzero"`
}

const taskCols = `id, text, by, state, summary, sessions, created, finished`

func scanTask(sc interface{ Scan(...any) error }) (LeadTask, error) {
	var t LeadTask
	var created, finished int64
	err := sc.Scan(&t.ID, &t.Text, &t.By, &t.State, &t.Summary, &t.Sessions, &created, &finished)
	if errors.Is(err, sql.ErrNoRows) {
		return LeadTask{}, ErrNotFound
	}
	t.Created, t.Finished = fromTS(created), fromTS(finished)
	return t, err
}

// AddLeadTask stores a new open task.
func (s *Store) AddLeadTask(text, by string, now time.Time) (LeadTask, error) {
	res, err := s.db.Exec(`INSERT INTO lead_tasks(text, by, state, created) VALUES(?, ?, ?, ?)`, text, by, TaskOpen, ts(now))
	if err != nil {
		return LeadTask{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return LeadTask{}, err
	}
	return s.LeadTask(id)
}

// LeadTask returns one task.
func (s *Store) LeadTask(id int64) (LeadTask, error) {
	return scanTask(s.db.QueryRow(`SELECT `+taskCols+` FROM lead_tasks WHERE id = ?`, id))
}

// OpenLeadTask returns the task the lead is on: the oldest open one.
func (s *Store) OpenLeadTask() (LeadTask, error) {
	return scanTask(s.db.QueryRow(`SELECT `+taskCols+` FROM lead_tasks WHERE state = ? ORDER BY created, id LIMIT 1`, TaskOpen))
}

// OpenLeadTasks counts the open tasks.
func (s *Store) OpenLeadTasks() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT count(*) FROM lead_tasks WHERE state = ?`, TaskOpen).Scan(&n)
	return n, err
}

// LeadTasks returns the newest tasks first.
func (s *Store) LeadTasks(limit int) ([]LeadTask, error) {
	rows, err := s.db.Query(`SELECT `+taskCols+` FROM lead_tasks ORDER BY created DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LeadTask{}
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// BumpLeadTask counts one more lead run for the task.
func (s *Store) BumpLeadTask(id int64) error {
	_, err := s.db.Exec(`UPDATE lead_tasks SET sessions = sessions + 1 WHERE id = ?`, id)
	return err
}

// CloseLeadTask ends an open task; ErrNotFound when it is not open.
func (s *Store) CloseLeadTask(id int64, state, summary string, now time.Time) error {
	res, err := s.db.Exec(`UPDATE lead_tasks SET state = ?, summary = ?, finished = ? WHERE id = ? AND state = ?`,
		state, summary, ts(now), id, TaskOpen)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
