package hostslot

import (
	"strings"
	"time"
)

// Order within the express lane. Express waiters are served FIFO, so on a
// machine that a CI pipeline shares with people and agents, a merge gate
// waited behind every scoped test filed before it. A waiter may declare an
// order: OrderFirst goes before OrderEarly, which goes before a waiter that
// declares none, and each order is FIFO in itself. It only decides who takes
// the next free slot: it stops no holder and adds no slot.
//
// The order is part of the ticket's name, not only of its record, so another
// waiter reads it the moment the ticket exists. A forge that predates orders
// sorts and reaps such a ticket like any other and serves the queue FIFO.

// EnvOrder declares an express waiter's order: OrderFirst or OrderEarly. Any
// other value, or none, goes after both; a stray value never fails a command.
// It is an environment variable with no flag beside it because a forge that
// predates it ignores the variable, where it would refuse the flag. The bulk
// lane ignores it.
const EnvOrder = "FORGE_SLOT_ORDER"

// The orders an express waiter may declare in EnvOrder, highest first.
const (
	OrderFirst = "first"
	OrderEarly = "early"
)

// orderMaxWait is how long a waiter lets higher orders go first: an order
// speeds a pipeline up, it never starves the rest of the lane. A var so tests
// can shrink it.
var orderMaxWait = 5 * time.Minute

type order int

const (
	orderNone order = iota
	orderEarly
	orderFirst
)

func parseOrder(s string) order {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case OrderFirst:
		return orderFirst
	case OrderEarly:
		return orderEarly
	}
	return orderNone
}

func (o order) String() string {
	switch o {
	case orderFirst:
		return OrderFirst
	case orderEarly:
		return OrderEarly
	}
	return ""
}

// suffix is what a ticket's name ends in, after its arrival time and pid.
func (o order) suffix() string {
	if o == orderNone {
		return ""
	}
	return "-" + o.String()
}

// ticketOrder is the order in a ticket's name.
func ticketOrder(name string) order {
	return parseOrder(name[strings.LastIndex(name, "-")+1:])
}

func (o Options) order() order { return parseOrder(lookupEnv(o.Env, EnvOrder)) }

// peers counts the live tickets of order o filed before mine ("" counts them
// all).
func (q queue) peers(mine string, o order) int {
	n := 0
	for _, h := range q.live(mine) {
		if parseOrder(h.Order) == o {
			n++
		}
	}
	return n
}

// above counts the live tickets of a higher order than o, whenever filed.
func (q queue) above(o order) int {
	n := 0
	for _, h := range q.live("") {
		if parseOrder(h.Order) > o {
			n++
		}
	}
	return n
}
