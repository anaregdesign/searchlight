package config

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	hitch "github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct"
)

func consumer(raw string) (string, error) {
	if !hitch.ValidKeyspace(raw) {
		return "", errors.New("invalid maintenance Consumer")
	}
	return raw, nil
}

func nonempty(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", errors.New("expected a nonempty path")
	}
	return raw, nil
}

func decode[T any](raw string) (T, error) {
	var value T
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&value); err != nil {
		return value, errors.New("invalid configuration JSON")
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return value, errors.New("unexpected trailing content")
	}
	return value, nil
}

func registrations(raw string) ([]direct.Index, error) {
	regs, err := decode[[]direct.Index](raw)
	if err != nil {
		return nil, err
	}
	return regs, direct.ValidateIndexes(regs)
}

func grants(raw string) ([]string, error) {
	uris, err := decode[[]string](raw)
	if err != nil || uris == nil {
		return nil, errors.New("expected a JSON array of metrics client URIs")
	}
	// The Direct SDK validates grant identities before opening any index.
	return uris, nil
}

func address(raw string) (string, error) {
	_, port, err := net.SplitHostPort(raw)
	n, e := strconv.ParseUint(port, 10, 16)
	if err != nil || e != nil || n == 0 || strings.ContainsAny(raw, " \t\r\n") {
		return "", errors.New("expected host and numeric port between 1 and 65535")
	}
	return raw, nil
}

func slots(raw string) (int, error) {
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 1024 {
		return 0, errors.New("expected 1 to 1024 slots")
	}
	return n, nil
}

func budget(raw string) (int64, error) {
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 384<<20 {
		return 0, errors.New("working budget must allow at least one Write")
	}
	return n, nil
}

func timeout(raw string) (time.Duration, error) {
	t, err := time.ParseDuration(raw)
	if err != nil || t < time.Millisecond || t > 10*time.Minute {
		return 0, errors.New("expected a duration between 1ms and 10m")
	}
	return t, nil
}

func boolean(raw string) (bool, error) {
	switch raw {
	case "true", "false":
		return raw == "true", nil
	default:
		return false, errors.New("expected true or false")
	}
}
