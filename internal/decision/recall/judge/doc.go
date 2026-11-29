// Package judge labels decision-recall cases with an LLM.
//
// The judge compares recorded decisions and commit links with fixture
// ground truth. It adds paraphrase matches the exact matcher in
// package recall does not accept, and it classifies reject and
// many-to-many cases. Deterministic scores stay as they are. Judge
// scores are a second set of counts.
//
// The client speaks an OpenAI-compatible Chat Completions endpoint or
// an Anthropic Messages endpoint. The API key is read from an
// environment variable by the caller. This package does not read a
// default key, and tests pass a fake client or an httptest server.
package judge
