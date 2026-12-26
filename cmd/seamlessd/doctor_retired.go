package main

import (
	"fmt"
	"strings"

	"github.com/arctop/seamless/internal/config"
)

// retiredKeysCheck is doctor's row for configuration that still names a
// feature switch Seamless no longer has: features.momentum and
// features.gamification in the file, or their SEAMLESS_FEATURES_* overrides
// in the environment. Momentum and gamification are always on now, so the
// keys parse (the file must keep loading) and do nothing; the row is info,
// naming each one so the owner can remove it. ok is false when nothing names
// one: no row.
func retiredKeysCheck(cfg config.Config, lookupEnv func(string) (string, bool)) (check, bool) {
	var named []string
	if keys := cfg.Features.RetiredKeys(); len(keys) > 0 {
		where := "the config file"
		if path := cfg.SourcePath(); path != "" {
			where = path
		}
		named = append(named, fmt.Sprintf("%s in %s", strings.Join(keys, " and "), where))
	}
	var env []string
	for _, name := range config.RetiredFeatureEnv {
		if _, set := lookupEnv(name); set {
			env = append(env, name)
		}
	}
	if len(env) > 0 {
		named = append(named, strings.Join(env, " and ")+" in the environment")
	}
	if len(named) == 0 {
		return check{}, false
	}
	return check{statusInfo, "retired keys", strings.Join(named, "; ") +
		": momentum and gamification are always on, so these switch nothing" + removeRetired(len(cfg.Features.RetiredKeys()) > 0)}, true
}

// removeRetired is what a retired-keys row tells the owner to do. A heading
// whose last key goes away reads as null, which the loader refuses for any
// block, so removing the keys alone could leave a file the daemon does not
// start with: the row says to remove such a heading with them, when it is the
// file (and not only the environment) that names one.
func removeRetired(inFile bool) string {
	if !inFile {
		return " -- remove them"
	}
	return " -- remove them, and any heading this leaves with nothing under it: the config does not load with an empty one"
}

// retiredChatKeysCheck is doctor's row for the chat keys Seamless no longer
// reads (config.RetiredChatKeys): the models and credentials of a chat client
// it does not have, and the windows of the two gardener passes that asked one.
// It names each key the file sets and each override in this environment, once,
// as info: a file seeded from an older seamless.yaml.example sets most of them,
// and nothing is wrong with the daemon. ok is false when nothing names one: no
// row.
func retiredChatKeysCheck(cfg config.Config, lookupEnv func(string) (string, bool)) (check, bool) {
	var named []string
	if keys := cfg.RetiredChatKeysSet(); len(keys) > 0 {
		named = append(named, fmt.Sprintf("%s in %s", strings.Join(keys, ", "), cfg.SourcePath()))
	}
	var env []string
	for _, k := range config.RetiredChatKeys {
		if _, set := lookupEnv(k.Env); set {
			env = append(env, k.Env)
		}
	}
	if len(env) > 0 {
		named = append(named, strings.Join(env, ", ")+" in the environment")
	}
	if len(named) == 0 {
		return check{}, false
	}
	return check{statusInfo, "retired chat keys", strings.Join(named, "; ") +
		": Seamless runs no chat model, so nothing reads these" + removeRetired(len(cfg.RetiredChatKeysSet()) > 0)}, true
}
