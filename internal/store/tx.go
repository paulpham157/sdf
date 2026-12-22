package store

import (
	"context"
	"database/sql"
)

// dbExec is the connection that holds a BEGIN IMMEDIATE transaction.
// *sql.Conn and *sql.Tx both implement it.
type dbExec interface {
	querier
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	PrepareContext(ctx context.Context, query string) (*sql.Stmt, error)
}

// Tx is an open write transaction on a Store. It is only valid inside the
// InsertLinked callback, on the goroutine that called it. Its methods do
// not take the store mutex and do not begin another transaction.
type Tx struct {
	q dbExec
}

func (t *Tx) LoadDecisions() ([]Decision, error) {
	return t.LoadDecisionsContext(context.Background())
}

func (t *Tx) LoadDecisionsContext(ctx context.Context) ([]Decision, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return loadDecisions(ctx, t.q)
}

func (t *Tx) LoadDecisionEdges() ([]DecisionEdge, error) {
	return t.LoadDecisionEdgesContext(context.Background())
}

func (t *Tx) LoadDecisionEdgesContext(ctx context.Context) ([]DecisionEdge, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return loadDecisionEdges(ctx, t.q)
}

func (t *Tx) LoadDecisionRetractions() ([]DecisionRetraction, error) {
	return t.LoadDecisionRetractionsContext(context.Background())
}

func (t *Tx) LoadDecisionRetractionsContext(ctx context.Context) ([]DecisionRetraction, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return loadDecisionRetractions(ctx, t.q)
}

func (t *Tx) LoadDecisionPaths() ([]DecisionPath, error) {
	return t.LoadDecisionPathsContext(context.Background())
}

func (t *Tx) LoadDecisionPathsContext(ctx context.Context) ([]DecisionPath, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return loadDecisionPaths(ctx, t.q)
}

func (t *Tx) LoadDecisionConfirmationsContext(ctx context.Context) ([]DecisionConfirmation, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return loadDecisionConfirmations(ctx, t.q)
}

func (t *Tx) KnownSession(id string) (bool, error) {
	return knownSession(context.Background(), t.q, id)
}

func (t *Tx) KnownCommit(sha string) (bool, error) {
	return knownCommit(context.Background(), t.q, sha)
}

// AppendDecisionEdge writes e when check returns nil. The insert is
// conflict-safe: a row with the same relation and endpoints is not written
// again. The caller is already inside InsertLinked's transaction, so this
// does not commit.
func (t *Tx) AppendDecisionEdge(e DecisionEdge, check func(DecisionGraph) error) error {
	return appendDecisionEdge(context.Background(), t.q, e, check)
}

// PromoteDecisionEdgeExists sets exists to 1 on the matching edge when the
// stored value is 0 or 2. It does not commit: the caller owns the transaction.
func (t *Tx) PromoteDecisionEdgeExists(relation, fromKind, fromRef, toKind, toRef string) (bool, error) {
	return promoteDecisionEdgeExists(context.Background(), t.q, relation, fromKind, fromRef, toKind, toRef)
}

// RecordDecisionEdgeCheckedMiss sets exists to 0 when the stored value is
// 2. It does not commit: the caller owns the transaction.
func (t *Tx) RecordDecisionEdgeCheckedMiss(relation, fromKind, fromRef, toKind, toRef string) (bool, error) {
	return recordDecisionEdgeCheckedMiss(context.Background(), t.q, relation, fromKind, fromRef, toKind, toRef)
}
