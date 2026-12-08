package config

import (
	"errors"
	"io"
	"os"
	"strings"
)

// FromFiles fills each named environment variable from the file whose path is
// in NAME_FILE, so a deployment can mount a connection URL that carries a
// password as a secret file instead of passing it in the container's
// environment, where `docker inspect` would show it.
//
// A variable whose NAME_FILE is unset is left as it is. Setting both NAME and
// NAME_FILE is an error, as is an unreadable or empty file. Errors name the
// variable only, never the path or the contents. Call it first in main, before
// any configuration is read.
func FromFiles(names ...string) error {
	var problems []string
	for _, name := range names {
		path := strings.TrimSpace(os.Getenv(name + "_FILE"))
		if path == "" {
			continue
		}
		if strings.TrimSpace(os.Getenv(name)) != "" {
			problems = append(problems, name+" and "+name+"_FILE must not both be set")
			continue
		}
		value, err := readFileVar(path)
		if err != nil {
			problems = append(problems, name+"_FILE "+err.Error())
			continue
		}
		if err := os.Setenv(name, value); err != nil {
			problems = append(problems, name+" could not be set")
		}
	}
	if len(problems) > 0 {
		return errors.New("config: " + strings.Join(problems, "; "))
	}
	return nil
}

func readFileVar(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", errors.New("could not be read")
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxSecretFile+1))
	if err != nil {
		return "", errors.New("could not be read")
	}
	if len(raw) > maxSecretFile {
		return "", errors.New("names a file that is too large")
	}
	value := strings.TrimSpace(string(raw))
	if value == "" {
		return "", errors.New("names an empty file")
	}
	return value, nil
}
