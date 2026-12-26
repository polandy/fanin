package model

// QuestionClass says whether a question needed the owner's decision.
type QuestionClass string

// The question classes.
const (
	// QuestionReal is a question whose answer decides something.
	QuestionReal QuestionClass = "real"
	// QuestionArtefact is a question that only reports a state and takes an acknowledgement.
	QuestionArtefact QuestionClass = "artefact"
)

// Class is the class of a question of kind k: the stalled and parked kinds only ask for an acknowledgement.
func (k QuestionKind) Class() QuestionClass {
	if k == QuestionStalled || k == QuestionParked || k == QuestionLearn || k == QuestionBudget {
		return QuestionArtefact
	}
	return QuestionReal
}
