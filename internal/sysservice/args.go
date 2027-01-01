package sysservice

import (
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"
)

// boolFlags are the flags of "serve" and "worker" that take no value.
var boolFlags = map[string]bool{"auto-update": true, "download-models": true, "takeover": true}

type flagValue struct{ name, value string }

// Flags are the flags of a command line, in the order given. A flag may be there
// more than once, as list flags add up.
type Flags []flagValue

// ParseFlags splits the flags of "serve" or "worker", without judging their
// names or values. It returns flag.ErrHelp when they ask for help.
func ParseFlags(args []string) (Flags, error) {
	var flags Flags
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" && i == len(args)-1 {
			break
		}
		// The argument is not quoted in errors: it may be the token, mistyped.
		name, ok := strings.CutPrefix(arg, "-")
		if !ok || name == "" {
			return nil, errors.New("unexpected argument")
		}
		name = strings.TrimPrefix(name, "-")
		if name == "" || name[0] == '-' || name[0] == '=' {
			return nil, errors.New("unexpected argument")
		}
		name, value, given := strings.Cut(name, "=")
		if name == "h" || name == "help" {
			return nil, flag.ErrHelp
		}
		if !given {
			switch {
			case boolFlags[name]:
				value = "true"
			case i+1 < len(args):
				i++
				value = args[i]
			default:
				return nil, fmt.Errorf("flag needs an argument: --%s", name)
			}
		}
		flags = append(flags, flagValue{name, value})
	}
	return flags, nil
}

// Get returns the value the flag was last given.
func (f Flags) Get(name string) (string, bool) {
	for _, v := range slices.Backward(f) {
		if v.name == name {
			return v.value, true
		}
	}
	return "", false
}

// Set gives the flag this one value.
func (f *Flags) Set(name, value string) {
	f.Delete(name)
	*f = append(*f, flagValue{name, value})
}

// Delete removes the flag.
func (f *Flags) Delete(name string) {
	*f = slices.DeleteFunc(*f, func(v flagValue) bool { return v.name == name })
}

// Args writes the flags as a command line.
func (f Flags) Args() []string {
	args := make([]string, len(f))
	for i, v := range f {
		args[i] = "--" + v.name + "=" + v.value
	}
	return args
}
