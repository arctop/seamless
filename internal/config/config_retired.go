package config

import (
	"bytes"
	"strings"

	"gopkg.in/yaml.v3"
)

// The chat keys, retired when Seamless stopped running a chat model: the
// models and the credentials that named one, and the windows of the two
// gardener passes that asked it (the monthly digest and the drafted tool-time
// rules). They follow Features.RetiredTell: a file written before still names
// them, and the loader refuses a key it does not know, so each stays a field
// that parses. Nothing judges the values, and the environment overrides are no
// longer read; doctor names every one still set.

// RetiredKey is a configuration key Seamless no longer reads: its dotted path
// in the file and its environment override.
type RetiredKey struct{ Key, Env string }

// RetiredChatKeys are the retired chat keys, in the order doctor names them.
var RetiredChatKeys = []RetiredKey{
	{"llm.openai.chat_model", "SEAMLESS_OPENAI_CHAT_MODEL"},
	{"llm.ollama.chat_model", "SEAMLESS_OLLAMA_CHAT_MODEL"},
	{"llm.anthropic.api_key", "SEAMLESS_ANTHROPIC_API_KEY"},
	{"llm.anthropic.base_url", "SEAMLESS_ANTHROPIC_BASE_URL"},
	{"llm.anthropic.chat_model", "SEAMLESS_ANTHROPIC_CHAT_MODEL"},
	{"gardener.digest_days", "SEAMLESS_GARDENER_DIGEST_DAYS"},
	{"gardener.trigger_mishaps", "SEAMLESS_GARDENER_TRIGGER_MISHAPS"},
	{"gardener.trigger_mishap_days", "SEAMLESS_GARDENER_TRIGGER_MISHAP_DAYS"},
}

// RetiredChatKeysSet names the retired chat keys the loaded file sets, whatever
// it sets them to, in RetiredChatKeys order. The environment is not among them:
// doctor reads that itself.
func (c Config) RetiredChatKeysSet() []string { return c.retiredChat }

// retiredChatKeysIn names the retired chat keys data holds. It reads the
// document rather than the decoded Config, where an empty string and a key that
// is not there look the same. data has already decoded strictly.
func retiredChatKeysIn(data []byte) []string {
	var doc yaml.Node
	if err := yaml.NewDecoder(bytes.NewReader(data)).Decode(&doc); err != nil || len(doc.Content) == 0 {
		return nil
	}
	var set []string
	for _, k := range RetiredChatKeys {
		node := doc.Content[0]
		for part := range strings.SplitSeq(k.Key, ".") {
			node = mappingValue(node, part)
		}
		if node != nil {
			set = append(set, k.Key)
		}
	}
	return set
}

// mappingValue is the value of key in a mapping node, nil when the node is no
// mapping or has no such key.
func mappingValue(node *yaml.Node, key string) *yaml.Node {
	if node != nil && node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}

// retiredMayBeNull reports whether a null at path, as explicitNullPath spells it
// ("config.llm.anthropic"), is let through: at a retired chat key, or at the
// anthropic block itself, which holds nothing but retired keys, so removing
// the ones doctor names leaves a bare "anthropic:" behind. Any other block
// left bare is refused as every null is, and doctor's row says to remove it
// with the keys.
func retiredMayBeNull(path string) bool {
	key := strings.TrimPrefix(path, "config.")
	if key == "llm.anthropic" {
		return true
	}
	for _, k := range RetiredChatKeys {
		if k.Key == key {
			return true
		}
	}
	return false
}
