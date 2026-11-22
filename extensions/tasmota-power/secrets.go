package main

import (
	"errors"
	"net/url"
	"strings"
)

// A saved password or token is never shown again, and a request may ask to
// keep it by leaving the field empty. It is kept only for the address it was
// saved for. Otherwise a person who may configure the extension, and never
// saw the secret, could name a server of their own and have it sent there.

var (
	errPasswordNeedsRetype = errors.New("The broker address changed. Enter the password again: a saved password is used only with the broker it was saved for.")
	errTokenNeedsRetype    = errors.New("The Home Assistant address changed. Enter the token again: a saved token is used only with the server it was saved for.")
	errPlugPasswordRetype  = errors.New("The plug's address changed. Enter its password again: a saved password is used only with the plug it was saved for.")
)

// sameBroker answers whether next would send the MQTT password to the broker
// saved sends it to. The built-in broker runs in this process, so a password
// that goes to it leaves for nowhere. Turning TLS off counts as a change.
func sameBroker(saved, next Settings) bool {
	if next.MQTTBuiltin {
		return true
	}
	if saved.MQTTBuiltin {
		return false
	}
	return strings.EqualFold(saved.brokerURL(), next.brokerURL())
}

// haOrigin is the scheme, host and port of a Home Assistant URL, or "".
func haOrigin(raw string) string {
	u, err := url.Parse(normalizeBaseURL(raw))
	if err != nil || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

// keepPassword fills next's MQTT password with the saved one when the request
// asked for that and the broker is the same.
func keepPassword(asked, saved Settings, next *Settings) error {
	if asked.MQTTPassword != "" || !asked.KeepPassword || saved.MQTTPassword == "" {
		return nil
	}
	if !sameBroker(saved, *next) {
		return errPasswordNeedsRetype
	}
	next.MQTTPassword = saved.MQTTPassword
	next.HasPassword = true
	return nil
}

// keepHAToken does for the Home Assistant token what keepPassword does for
// the MQTT password.
func keepHAToken(asked, saved Settings, next *Settings) error {
	if strings.TrimSpace(asked.HAToken) != "" || !asked.KeepHAToken || saved.HAToken == "" {
		return nil
	}
	if haOrigin(saved.HAURL) != haOrigin(next.HAURL) {
		return errTokenNeedsRetype
	}
	next.HAToken = saved.HAToken
	next.HasHAToken = true
	return nil
}
