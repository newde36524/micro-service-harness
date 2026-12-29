package memory

import (
	"testing"

	"github.com/newde36524/micro-service-harness/internal/induction"
)

func TestGraphApprovalSeparation(t *testing.T) {
	s, _ := newStore(t)
	c := lateCard{id: "tx", topic: "事务", advice: "事务提交成功后通知", graph: true, version: 1}
	if _, err := s.Exec(`INSERT INTO rules VALUES('tx','a','learned.semantic.t',1,1);
 INSERT INTO m61_cards VALUES('tx','事务','','事务提交成功后通知');`); err != nil {
		t.Fatal(err)
	}
	check := func(direct, graph bool) {
		t.Helper()
		tx, err := s.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		for _, g := range []bool{false, true} {
			c.graph = g
			id, err := currentApproval(tx, Event{Root: "a"}, c)
			if err != nil || g && (id != 0) != graph || !g && (id != 0) != direct {
				t.Fatal("wrong review", g, id, err)
			}
			other, err := currentApproval(tx, Event{Root: "b"}, c)
			if err != nil || other != 0 {
				t.Fatal("other project inherited approval")
			}
			c.version = 2
			other, err = currentApproval(tx, Event{Root: "a"}, c)
			if err != nil || other != 0 {
				t.Fatal("new version inherited approval")
			}
			c.version = 1
		}
	}
	for i, args := range [][]string{{"approve", "tx"}, {"graph", "approve", "tx"}, {"graph", "disable", "tx"}} {
		if err := s.Guards("a", args); err != nil {
			t.Fatal(err)
		}
		check(true, i == 1)
	}
	if graphCondition("分层", "处理器不得直接依赖数据库包").spec != "" {
		t.Fatal("expanded direct-only preference")
	}
}

func TestGraphRecheckRejectsFalseFix(t *testing.T) {
	before := induction.Facts{Surface: "original", Boundary: "core-clean", InfraDepth: 2}
	const spec = "go.graph.core.infra.v1"
	good := induction.Facts{Surface: "original", Boundary: "core-clean", GraphComplete: true}
	if graphResult(spec, before, good) != "fixed" {
		t.Fatal("clean")
	}
	for _, change := range []func(*induction.Facts){
		func(f *induction.Facts) { f.Surface = "removed" },
		func(f *induction.Facts) { f.Boundary = "handler-clean" },
		func(f *induction.Facts) { f.GraphComplete = false },
		func(f *induction.Facts) { f.SQLDepth = 3 },
		func(f *induction.Facts) { f.InfraDepth = 3 },
	} {
		after := good
		change(&after)
		if graphResult(spec, before, after) == "fixed" {
			t.Fatal(after)
		}
	}
}

func TestReverseRecheck(t *testing.T) {
	const spec = "go.reverse.handler.sql.v1"
	makeFacts := func(f induction.ReverseFact) induction.Facts {
		return induction.Facts{Surface: "same", Reverse: map[string]induction.ReverseFact{handlerSQL: f}}
	}
	before := makeFacts(induction.ReverseFact{Witness: "entry", Depth: 3, Residual: true})
	good := makeFacts(induction.ReverseFact{Witness: "entry"})
	if reverseResult(spec, before, good) != "fixed" || reverseResult(spec, before, before) != "failed" {
		t.Fatal("wrong outcome")
	}
	for _, f := range []induction.ReverseFact{{}, {Witness: "changed"}, {Witness: "entry", Incomplete: true}, {Witness: "entry", Residual: true}} {
		if reverseResult(spec, before, makeFacts(f)) != "unknown" {
			t.Fatal(f)
		}
	}
}

func TestReverseIndependentReview(t *testing.T) {
	s, _ := newStore(t)
	_, err := s.Exec(`INSERT INTO rules VALUES('h','a','learned.semantic.h',1,1);
 INSERT INTO m61_cards VALUES('h','分层','','处理器不得间接依赖数据库包');`)
	if err != nil {
		t.Fatal(err)
	}
	for i, mode := range [][]string{{"graph", "approve", "h"}, {"reverse", "approve", "h"}, {"reverse", "disable", "h"}} {
		if err = s.Guards("a", mode); err != nil {
			t.Fatal(err)
		}
		tx, err := s.Begin()
		if err != nil {
			t.Fatal(err)
		}
		for _, rev := range []bool{false, true} {
			c := lateCard{id: "h", version: 1, topic: "分层", advice: "处理器不得间接依赖数据库包", graph: !rev, reverse: rev}
			id, err := currentApproval(tx, Event{Root: "a"}, c)
			if err != nil || (id > 0) != (!rev || i == 1) {
				t.Fatal(i, rev, id, err)
			}
		}
		tx.Rollback()
	}
}

func TestNewReverseImpact(t *testing.T) {
	const family = "core.infra"
	before := induction.Facts{Digest: "old", Reverse: map[string]induction.ReverseFact{}}
	after := induction.Facts{Reverse: map[string]induction.ReverseFact{family: {Witness: "upstream", Depth: 2}}}
	p := changePair{before: before, after: after}
	for _, f := range []induction.ReverseFact{{}, {Witness: "another"}, {Witness: "upstream", Incomplete: true}, {Witness: "upstream", Depth: 2}} {
		p.before.Reverse[family] = f
		if newReverseImpact(p, family) {
			t.Fatal(f)
		}
	}
	p.before.Reverse[family] = induction.ReverseFact{Witness: "upstream"}
	if !newReverseImpact(p, family) {
		t.Fatal("missed new edge")
	}
}
