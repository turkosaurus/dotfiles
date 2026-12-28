package main

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
)

func TestPlanState(t *testing.T) {
	closed := func(prs []plan.PR, issues ...plan.Issue) plan.Plan {
		return plan.Plan{Status: plan.StatusClosed, PRs: prs, Issues: issues}
	}
	done := plan.Issue{Closed: true, Reason: "completed"}
	notPlanned := plan.Issue{Closed: true, Reason: "not_planned"}
	dup := plan.Issue{Closed: true, Reason: "duplicate"}
	tests := []struct {
		name string
		p    plan.Plan
		want state
	}{
		{"open", plan.Plan{Status: plan.StatusOpen}, stateOpen},
		{"waiting", plan.Plan{Status: plan.StatusWaiting}, stateWaiting},
		{"working", plan.Plan{Status: plan.StatusWorking}, stateWorking},
		{"no status", plan.Plan{}, stateUnknown},
		{"closed bare", closed(nil), stateDone},
		{"merged", closed([]plan.PR{{State: "MERGED"}}), stateDone},
		{"pr closed", closed([]plan.PR{{State: "CLOSED"}}), stateDropped},
		{"merged beats closed", closed([]plan.PR{{State: "CLOSED"}, {State: "MERGED"}}), stateDone},
		{"merged beats not planned", closed([]plan.PR{{State: "MERGED"}}, notPlanned), stateDone},
		{"issue completed", closed(nil, done), stateDone},
		{"issue no reason", closed(nil, plan.Issue{Closed: true}), stateDone},
		{"issue not planned", closed(nil, notPlanned), stateDropped},
		{"issue duplicate", closed(nil, dup), stateDropped},
		{"one completed", closed(nil, notPlanned, done), stateDone},
		{"open issue ignored", closed(nil, plan.Issue{}, notPlanned), stateDropped},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, planState(tt.p), tt.name)
	}
}

func TestIssueAndPRStyle(t *testing.T) {
	assert.Same(t, roleDone, issueStyle(plan.Issue{Closed: true}))
	assert.Same(t, roleMuted, issueStyle(plan.Issue{Closed: true, Reason: "not_planned"}))
	assert.Same(t, roleActive, issueStyle(plan.Issue{Project: plan.IssueProject{Status: "In Progress"}}))
	assert.Same(t, rolePlain, issueStyle(plan.Issue{}))

	assert.Same(t, roleDone, prStyle(plan.PR{State: "MERGED", Mergeable: "unknown"}))
	assert.Same(t, roleMuted, prStyle(plan.PR{State: "CLOSED"}))
	assert.Same(t, roleAttention, prStyle(plan.PR{State: "OPEN", Mergeable: "conflicting"}))
	assert.Same(t, roleActive, prStyle(plan.PR{State: "OPEN", Mergeable: "clean"}))
	assert.Same(t, rolePlain, prStyle(plan.PR{State: "OPEN", Mergeable: "draft"}))
}
