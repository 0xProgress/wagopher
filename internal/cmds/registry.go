// SPDX-License-Identifier: AGPL-3.0-only

package cmds

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Command describes one built-in chat command.
type Command struct {
	Name     string
	Aliases  []string
	Category string
	Summary  string
	Usage    string
	Examples []string
	Requires []string
	Run      func(ctx context.Context, commandCtx *Ctx, args []string) error
}

// Registry stores the command set and its aliases.
type Registry struct {
	mu       sync.RWMutex
	byName   map[string]*Command
	commands []*Command
}

// NewRegistry creates an empty command registry.
func NewRegistry() *Registry {
	return &Registry{byName: make(map[string]*Command)}
}

// Register adds a command and all its aliases.
func (r *Registry) Register(command *Command) error {
	if command == nil {
		return errors.New("command must not be nil")
	}
	if command.Name == "" || command.Category == "" || command.Summary == "" || command.Usage == "" || len(command.Examples) == 0 || command.Run == nil {
		return errors.New("command name, category, summary, usage, examples, and handler are required")
	}
	if !validCommandName(command.Name) {
		return fmt.Errorf("invalid command name %q", command.Name)
	}
	copyCommand := *command
	copyCommand.Aliases = append([]string(nil), command.Aliases...)
	copyCommand.Examples = append([]string(nil), command.Examples...)
	copyCommand.Requires = append([]string(nil), command.Requires...)

	r.mu.Lock()
	defer r.mu.Unlock()
	names := append([]string{copyCommand.Name}, copyCommand.Aliases...)
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		if !validCommandName(name) {
			return fmt.Errorf("invalid command name %q", name)
		}
		if _, exists := seen[name]; exists {
			return fmt.Errorf("command name %q is repeated", name)
		}
		seen[name] = struct{}{}
		if _, exists := r.byName[name]; exists {
			return fmt.Errorf("command name %q is already registered", name)
		}
	}
	r.commands = append(r.commands, &copyCommand)
	for _, name := range names {
		r.byName[name] = &copyCommand
	}
	return nil
}

// Lookup finds a command by name or alias.
func (r *Registry) Lookup(name string) (*Command, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	command, ok := r.byName[strings.ToLower(name)]
	if !ok {
		return nil, false
	}
	return cloneCommand(command), true
}

// List returns registered commands in category and name order.
func (r *Registry) List() []*Command {
	r.mu.RLock()
	defer r.mu.RUnlock()
	commands := make([]*Command, len(r.commands))
	for i, command := range r.commands {
		commands[i] = cloneCommand(command)
	}
	sort.Slice(commands, func(i, j int) bool {
		if commands[i].Category == commands[j].Category {
			return commands[i].Name < commands[j].Name
		}
		return commands[i].Category < commands[j].Category
	})
	return commands
}

func cloneCommand(command *Command) *Command {
	copyCommand := *command
	copyCommand.Aliases = append([]string(nil), command.Aliases...)
	copyCommand.Examples = append([]string(nil), command.Examples...)
	copyCommand.Requires = append([]string(nil), command.Requires...)
	return &copyCommand
}

func validCommandName(name string) bool {
	if name == "" {
		return false
	}
	for _, char := range name {
		if (char < 'a' || char > 'z') && (char < '0' || char > '9') {
			return false
		}
	}
	return true
}

var defaultRegistry = NewRegistry()

// Register adds a command to the process-wide built-in registry.
func Register(command *Command) {
	if err := defaultRegistry.Register(command); err != nil {
		panic(err)
	}
}

// DefaultRegistry returns the process-wide built-in command registry.
func DefaultRegistry() *Registry {
	return defaultRegistry
}
