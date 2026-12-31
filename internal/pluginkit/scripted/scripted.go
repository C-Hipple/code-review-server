// Package scripted plays the model's side of an agent's conversations, so a
// plugin's tests can run its agents without a model.
package scripted

import (
	"context"
	"crs/internal/pluginkit"
	"encoding/json"
	"errors"
	"time"
)

// Model hands out its conversations in order, one for each run of an agent. A
// run past the last gets a conversation without turns, which fails.
type Model struct {
	Conversations []*Conversation
	started       int
}

// New is a model that plays the conversations given.
func New(conversations ...*Conversation) *Model { return &Model{Conversations: conversations} }

// StartChat makes a *Model a pluginkit.ChatModel.
func (m *Model) StartChat(system string, tools []pluginkit.ChatTool) pluginkit.Conversation {
	if m.started == len(m.Conversations) {
		m.Conversations = append(m.Conversations, &Conversation{})
	}
	c := m.Conversations[m.started]
	m.started++
	c.System, c.Tools = system, tools
	return c
}

// Conversation is one whose model side is a list of turns, and a record of the
// other side: what the agent said and asked for.
type Conversation struct {
	// Turns are the model's, in order. Asking for one past the last is an
	// error, as from an API that is down.
	Turns []pluginkit.ChatTurn
	// Fails are what the first requests fail with, before the first turn.
	Fails []error
	// Takes is how long the model takes over a turn; in a synctest bubble that
	// costs a test nothing.
	Takes time.Duration

	System   string
	Tools    []pluginkit.ChatTool
	Users    []string // the messages the agent wrote, the prompt first
	Results  [][]pluginkit.ToolResult
	Requires []string // what each turn was made to call: "" for anything

	next int
}

// Says is a conversation of these turns.
func Says(turns ...pluginkit.ChatTurn) *Conversation { return &Conversation{Turns: turns} }

// ErrDown is what a conversation out of turns fails with.
var ErrDown = errors.New("the API is down")

func (c *Conversation) AddUser(text string) { c.Users = append(c.Users, text) }

func (c *Conversation) AddToolResults(results []pluginkit.ToolResult) {
	c.Results = append(c.Results, results)
}

func (c *Conversation) Next(ctx context.Context, require string) (pluginkit.ChatTurn, error) {
	c.Requires = append(c.Requires, require)
	if c.Takes > 0 {
		select {
		case <-time.After(c.Takes):
		case <-ctx.Done():
		}
	}
	if err := ctx.Err(); err != nil {
		return pluginkit.ChatTurn{}, err
	}
	if len(c.Fails) > 0 {
		err := c.Fails[0]
		c.Fails = c.Fails[1:]
		return pluginkit.ChatTurn{}, err
	}
	if c.next == len(c.Turns) {
		return pluginkit.ChatTurn{}, ErrDown
	}
	c.next++
	return c.Turns[c.next-1], nil
}

// ToolNames are the tools the conversation offered, in order.
func (c *Conversation) ToolNames() []string {
	names := make([]string, len(c.Tools))
	for i, tl := range c.Tools {
		names[i] = tl.Name
	}
	return names
}

// Call is a turn that calls one tool, with args as JSON.
func Call(name, args string) pluginkit.ChatTurn {
	return pluginkit.ChatTurn{ToolCalls: []pluginkit.ToolCall{{ID: name + "-id", Name: name, Args: json.RawMessage(args)}}}
}

// Text is a turn that only writes.
func Text(text string) pluginkit.ChatTurn { return pluginkit.ChatTurn{Text: text} }
