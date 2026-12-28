package main

import (
	"errors"
	"fmt"
	"regexp"

	"github.com/foobatman/mindstack-factory-runner/internal/uplink"
)

// The control plane this program was built for, set by the Makefile. The key is
// the protocol.KeyPin of its public key.
var builtinURL, builtinPin string

// trustTheMessage is said where the key comes from the message with the code: the
// checks then hold only as far as that message does.
const trustTheMessage = "The address and the key come from the message with the code, and whoever has that key\n" +
	"controls this Mac's runner. Go on only if nobody else could have changed the message.\n"

var pinRe = regexp.MustCompile(`\A[A-Za-z0-9_-]{43}\z`)

// controlPlane decides which control plane to enroll with, and which key it must
// have, from what was typed and what is built in. Nothing is assumed: any other
// program could be listening at a default address.
func controlPlane(url, key string) (address, pin, warning string, err error) {
	builtin := ""
	if builtinURL != "" {
		if builtin, err = uplink.CheckURL(builtinURL); err != nil || !pinRe.MatchString(builtinPin) {
			return "", "", "", errors.New("this program was built with a control plane address but no usable key: see the Makefile")
		}
	}
	if url == "" && key == "" && builtin != "" {
		return builtin, builtinPin, "", nil
	}
	if url == "" {
		return "", "", "", errors.New("-url and -key are needed: run the whole command that came with the code")
	}
	if address, err = uplink.CheckURL(url); err != nil {
		return "", "", "", err
	}
	if key == "" && address == builtin {
		return address, builtinPin, "", nil
	}
	if key == "" {
		return "", "", "", errors.New("-key is needed for this address: run the whole command that came with the code")
	}
	if !pinRe.MatchString(key) {
		return "", "", "", errors.New("-key is not a control plane's key: copy it from the command that came with the code")
	}
	if builtin == "" {
		warning = trustTheMessage
	} else if address != builtin || key != builtinPin {
		warning = fmt.Sprintf("Warning: this is not the control plane this program was built for, %s.\n"+
			"Go on only if the person who runs yours gave you this command.\n", builtin)
	}
	return address, key, warning, nil
}
