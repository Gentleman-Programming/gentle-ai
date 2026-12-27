package main

import (
	"encoding/json"
	"fmt"
	"path/filepath"
)

func assessEscalationJourneys() []Journey {
	return []Journey{{
		ID:     "j130-assess-escalation-reaches-start",
		Title:  "Escalated README instructions reach a high-risk review through the printed STATUS and START",
		Source: "#6401: a caller choosing lenses must not have to repeat the escalation or edit START",
		Steps: []Step{
			{Name: "fixture: repository", Fixture: baseRepo},
			{Name: "fixture: update README deployment instructions", Fixture: func(s *Sandbox) error {
				return s.write(filepath.Join(s.Repo, "README.md"), "# Setup\nBefore deployment, back up the database and run the migration.\n")
			}},
			{Name: "escalate on ASSESS only, add lenses to STATUS, then run START unchanged", Requires: &Capability{
				Verb: []string{"review", "assess"}, Flags: []string{"--escalate-item", "--escalate-reason", "--json"},
			}, Composite: followAssessedEscalation},
		},
	}}
}

// #6401: use each printed command, not a new STATUS built from remembered flags.
func followAssessedEscalation(r *journeyRun) error {
	assessed := r.run([]string{"review", "assess", "--cwd", r.sandbox.Repo, "--json",
		"--escalate-item", "5", "--escalate-reason", "Changes deployment and migration instructions"}, false)
	var assessment struct {
		Risk           string `json:"risk"`
		ReviewDue      bool   `json:"review_due"`
		NextTransition struct {
			Command string `json:"command"`
		} `json:"next_transition"`
	}
	if err := json.Unmarshal([]byte(assessed.Stdout), &assessment); err != nil || assessed.ExitCode != 0 || assessment.Risk != "high" || !assessment.ReviewDue {
		return fmt.Errorf("expected high, due ASSESS: exit=%d result=%+v decode=%v", assessed.ExitCode, assessment, err)
	}
	args, err := printedCommandArguments(assessment.NextTransition.Command)
	if err != nil {
		return err
	}
	preflight := r.run(append(args, "--lenses", "risk,readability", "--lenses-reason", "Migration steps and operator instructions"), false)
	var status statusEnvelope
	if err := json.Unmarshal([]byte(preflight.Stdout), &status); err != nil || preflight.ExitCode != 0 || status.NextTransition.Execute.Operation != "review.start" {
		return fmt.Errorf("expected STATUS to offer START: exit=%d transition=%+v decode=%v", preflight.ExitCode, status.NextTransition, err)
	}
	started, err := runPrintedTransition(r, status)
	if err != nil {
		return err
	}
	var result struct {
		Action    string `json:"action"`
		RiskLevel string `json:"risk_level"`
	}
	if err := json.Unmarshal([]byte(started.Stdout), &result); err != nil || started.ExitCode != 0 || result.RiskLevel != "high" ||
		// Builds before START stopped asking answered with consent_required.
		result.Action != "created" && result.Action != "consent_required" {
		return fmt.Errorf("expected a high-risk review from START: exit=%d result=%+v decode=%v", started.ExitCode, result, err)
	}
	return nil
}
