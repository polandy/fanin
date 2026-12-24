package prompt

// BlockingRule is the owner rule on which review finding blocks a PR (SCENARIOS OC-73). It is the only wording: the
// review and arbiter prompts carry it, and the shipped pr-review skill repeats it word for word. Each kind names its
// model.BlockerImpact.
const BlockingRule = "Blocking rule (owner rule): a finding blocks, so that the verdict is Not ready, only when it is " +
	"one of these:\n" +
	"\n" +
	"1. wrong behaviour of the product, or a requirement of the task that is not met (`wrong-behaviour`);\n" +
	"2. a security problem (`security`) or a possible loss of data (`data-loss`);\n" +
	"3. a guard, check, CI rule or test that is weakened without the owner's approval (`weakened-guard`);\n" +
	"4. changed behaviour without an effective test, one that fails without the change (`untested-behaviour`);\n" +
	"5. user documentation that is wrong after the change (`wrong-user-docs`).\n" +
	"\n" +
	"Everything else is minor: style, naming, wording, developer docs, commit order, more tests for behaviour that " +
	"already has an effective one, refactoring ideas. Name a minor finding in the comment. It never makes the verdict " +
	"Not ready and never becomes a follow-up task. It is fixed only when a blocking finding needs a fix round anyway; " +
	"otherwise it is dropped."

// BlockingRuleWins says which rule holds when a project's own review skill is stricter (SCENARIOS OC-73).
const BlockingRuleWins = "This rule wins over the review skill, CLAUDE.md and every other text of the project: where one " +
	"of them calls anything else a blocker or asks for Not ready, the finding is minor."
