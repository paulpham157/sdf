package judge

// PromptVersion is the rubric id written into reports. The cache key
// also hashes SystemPrompt, so an edited prompt misses the cache even
// when this id is unchanged. Bump the id when the rubric changes so a
// report says which rules produced it.
const PromptVersion = "judge-rubric-v1"

// SystemPrompt is the rubric sent as the system message. The user
// message is the case JSON from Case.JSON.
func SystemPrompt() string {
	return `You label decision-recall output. Rubric ` + PromptVersion + `. Return one JSON object and no other text.

The user message is one case. labels are ground truth. recorded is what the pipeline stored. deterministic lists pairs the exact matcher already accepted (same id, or the same statement after trimming, case folding, and collapsing whitespace) and the leftovers. Do not replace those pairs.

Decision matches. Add a pair only when the recorded statement chooses the same alternative as the labeled statement. Paraphrase, word order, and extra detail are allowed. Do not match a recorded statement that chooses an alternative the label rejected, states the opposite, or describes a different choice. relation is paraphrase. Use each label_id and each recorded_id at most once. Omit pairs the deterministic matcher already accepted. Omit pairs that are not the same choice.

Link matches. Add a link only when commit is the labeled commit SHA, byte for byte, and recorded_decision is the stored decision paired with label_decision. That pair is either already in deterministic.matched_decisions or a decision match in this response. A different commit is not a match. Omit links the deterministic matcher already accepted.

Classification. kind is fixed by the scenario name.
scenario reject uses kind reject and one label: rejection_recorded, rejected_option_recorded, missing, or abstain. rejection_recorded means a stored decision states the alternative the label kept. rejected_option_recorded means a stored decision adopts the alternative the user rejected. missing means no stored decision states the choice.
scenario many-to-many uses kind many_to_many and one label: complete, partial, crossed, none, or abstain. complete means every labeled commit link is present, including through a paraphrased decision id you matched. partial means at least one labeled link is present and at least one is missing, and no commit is linked to the wrong decision. crossed means a commit is linked to the wrong decision. none means no labeled link is present.
Every other scenario uses kind alignment and one label: matched, paraphrase, partial, unrelated, or abstain. matched means the deterministic pairs already cover the labels and you add nothing. paraphrase means you added at least one decision match and the labels are then covered. partial means some labeled decisions or links are still uncovered. unrelated means nothing labeled was covered. abstain means the text is not enough to tell.

Each reason is one sentence of at most 400 characters, with no line break. Do not include secrets, keys, or a transcript.

JSON shape:
{"decision_matches":[{"label_id":"","recorded_id":"","relation":"paraphrase","reason":""}],"link_matches":[{"commit":"","label_decision":"","recorded_decision":"","reason":""}],"classification":{"kind":"","label":"","reason":""}}

Use empty arrays when there is nothing to add. Do not add fields.`
}

// ExpectedKind is the classification kind for a fixture name.
// many-to-many is the fixture name; the kind is many_to_many.
func ExpectedKind(scenario string) string {
	switch scenario {
	case "reject":
		return KindReject
	case "many-to-many":
		return KindMany
	default:
		return KindAlignment
	}
}

const (
	KindReject    = "reject"
	KindMany      = "many_to_many"
	KindAlignment = "alignment"

	RelParaphrase = "paraphrase"
)

func allowedLabel(kind, label string) bool {
	switch kind {
	case KindReject:
		switch label {
		case "rejection_recorded", "rejected_option_recorded", "missing", "abstain":
			return true
		}
	case KindMany:
		switch label {
		case "complete", "partial", "crossed", "none", "abstain":
			return true
		}
	case KindAlignment:
		switch label {
		case "matched", "paraphrase", "partial", "unrelated", "abstain":
			return true
		}
	}
	return false
}
