package model

import "context"

// ActorOwner is the actor of a command authenticated with the owner token.
const ActorOwner = "owner"

// ActorQueue is the actor of a command authenticated with the queue token.
const ActorQueue = "queue"

// ActorConfirm is the actor of a confirmation approved or denied with the confirm token.
const ActorConfirm = "owner-confirm"

// ActorFanind is the actor of a step fanind takes on its own, such as widening a task's scope (SCENARIOS SC-4).
const ActorFanind = "fanind"

type actorKey struct{}

// WithActor returns ctx carrying actor, the caller a command acts for; the store stamps it on the events the
// command appends (SCENARIOS PA-2).
func WithActor(ctx context.Context, actor string) context.Context {
	return context.WithValue(ctx, actorKey{}, actor)
}

// ActorFrom returns the actor ctx carries, empty when it carries none.
func ActorFrom(ctx context.Context) string {
	a, _ := ctx.Value(actorKey{}).(string)
	return a
}
