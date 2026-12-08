package event

type EditorialState string

const (
	EditorialCollecting   EditorialState = "collecting"
	EditorialMerging      EditorialState = "merging"
	EditorialFactChecking EditorialState = "fact_checking"
	EditorialEditing      EditorialState = "editing"
	EditorialFormatting   EditorialState = "formatting"
	EditorialReady        EditorialState = "ready"
	EditorialRejected     EditorialState = "rejected"
)

func (s EditorialState) IsTerminal() bool {
	return s == EditorialRejected
}

func (s EditorialState) CanTransitionTo(next EditorialState) bool {
	if s.IsTerminal() {
		return false
	}
	order := map[EditorialState]int{
		EditorialCollecting:   0,
		EditorialMerging:      1,
		EditorialFactChecking: 2,
		EditorialEditing:      3,
		EditorialFormatting:   4,
		EditorialReady:        5,
		EditorialRejected:     99,
	}
	if next == EditorialRejected {
		return true
	}
	return order[next] >= order[s]
}

type PublicationStatus string

const (
	PublicationNone      PublicationStatus = "none"
	PublicationDraft     PublicationStatus = "draft"
	PublicationScheduled PublicationStatus = "scheduled"
	PublicationPublished PublicationStatus = "published"
	PublicationFailed    PublicationStatus = "failed"
	PublicationCancelled PublicationStatus = "cancelled"
)
