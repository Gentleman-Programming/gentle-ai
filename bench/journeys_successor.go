package main

import "fmt"

func successorJourneys() []Journey {
	return []Journey{{
		ID: "j131-unknown-causality-successor", Title: "Fix a corroborated finding in a mixed escalation and follow the offered START", Source: "#6646",
		Steps: []Step{
			{Name: "repository", Fixture: baseRepo},
			{Name: "stage the incorrect return", Fixture: stageCaptureEvidenceDescriptorCorrection},
			{Name: "capture mixed findings and stop on unchanged bytes", Composite: escalateMixedFindings},
			{Name: "change only the corroborated return", Fixture: writeCorrectedCandidate},
			{Name: "execute ordinary successor without maintenance", Composite: followSuccessor},
		},
	}}
}

func escalateMixedFindings(r *journeyRun) error {
	lineage, err := startAtomicTransactionFromSelectorlessStatus(r)
	if err != nil {
		return err
	}
	r.sandbox.Lineage = lineage
	s, err := readAtomicReviewStatus(r, lineage)
	if err != nil {
		return err
	}
	if len(s.NextTransition.Collect.Inputs) != 1 {
		return fmt.Errorf("want one reviewer: %+v", s.NextTransition)
	}
	payload := fmt.Sprintf(`{"subject_hash":%q,"inspection":{"status":"completed","paths":["candidate.go"]},
 "findings":[{"location":"candidate.go:3","severity":"CRITICAL","claim":"wrong return value","proof_refs":["candidate.go:3 returns 3 instead of 2"],"evidence_class":"deterministic","causal_disposition":"introduced"},
 {"location":"candidate.go:1","severity":"CRITICAL","claim":"package name may collide","proof_refs":["candidate.go:1 declares package candidate"],"evidence_class":"deterministic","causal_disposition":"unknown"}],
 "evidence":["inspected the frozen return and package name"]}`, s.NextTransition.Collect.Inputs[0].ArtifactSubject.SubjectHash)
	path, err := writeScratch(r.sandbox, "mixed.json", []byte(payload))
	if err != nil {
		return err
	}
	capture := r.run([]string{"review", "capture-result", "--cwd", r.sandbox.Repo, "--lineage", lineage, "--target", s.argument("target"), "--expected-revision", s.argument("expected-revision"), "--lens", s.argument("lens"), "--order", s.argument("order"), "--input", path}, true)
	if capture.ExitCode != 0 {
		return fmt.Errorf("capture: %s", capture.Stderr)
	}
	s, err = readAtomicReviewStatus(r, lineage)
	if err != nil || s.Authority.State != "escalated" || s.NextTransition.Kind != "stop" {
		return fmt.Errorf("expected escalation stop: %+v %v", s.NextTransition, err)
	}
	return nil
}

func followSuccessor(r *journeyRun) error {
	s, err := readAtomicReviewStatus(r, r.sandbox.Lineage)
	if err != nil {
		return err
	}
	lineage := s.executeArgument("lineage")
	if s.NextTransition.Execute.Operation != "review.start" || lineage == "" || lineage == r.sandbox.Lineage {
		return fmt.Errorf("expected ordinary successor: %+v", s.NextTransition)
	}
	started, err := runPrintedTransitionAt(r, r.sandbox.Repo, s)
	if err != nil {
		return err
	}
	if started.ExitCode != 0 {
		return fmt.Errorf("START: %s", started.Stderr)
	}
	_, err = decodeAtomicReviewStart(started, lineage)
	return err
}
