package editorial

import (
	"sort"
	"strings"
)

// ChannelFit is the classifier's opinion about one channel.
type ChannelFit struct {
	Fit   float64 `json:"fit"`
	Angle string  `json:"angle"`
}

// Analysis is the structured classifier output for a story.
type Analysis struct {
	IsNews          bool     `json:"is_news"`
	IsAdvertisement bool     `json:"is_advertisement"`
	IsWar           bool     `json:"is_war"`
	IsUnreliable    bool     `json:"is_unreliable"`
	Headline        string   `json:"headline"`
	Summary         string   `json:"summary"`
	Facts           []string `json:"facts"`
	Links           []string `json:"links"`
	Category        string   `json:"category"`
	Importance      float64  `json:"importance"`
	Urgency         string   `json:"urgency"`
	Humor           float64  `json:"humor"`
	// Topic is the main subject, not a passing mention: ai, tech, news, other.
	Topic           string                `json:"topic"`
	TopicConfidence float64               `json:"topic_confidence"`
	Channels        map[string]ChannelFit `json:"channels"`
	Reason          string                `json:"reason"`
}

// Urgency values.
const (
	UrgencyBreaking  = "breaking"
	UrgencyNormal    = "normal"
	UrgencyEvergreen = "evergreen"
)

// Topic values. The classifier names the main subject of the story.
const (
	TopicAI    = "ai"
	TopicTech  = "tech"
	TopicNews  = "news"
	TopicOther = "other"
)

// AITopicMinConfidence is how sure the classifier must be that AI is the main
// subject before a story may go to eDiag AI. A passing mention is not enough
// (t.me/ediagAI/800 was a non-AI post).
const AITopicMinConfidence = 0.8

// Choice is one channel selected for a story.
type Choice struct {
	ChannelID string
	Fit       float64
	Angle     string
}

// Decision is the result of routing a story.
type Decision struct {
	Reject  string
	Choices []Choice
	Urgent  bool
}

// Route applies the hard content policy and picks target channels.
//
// Hard rules (never overridden by the model's channel scores):
//   - advertisements are dropped;
//   - anything about war is dropped in every channel;
//   - unreliable items (rumours, clickbait without facts) are dropped;
//   - non-news (chatter, channel announcements) is dropped.
//
// Politics is allowed in all channels.
func Route(a Analysis, profiles []Profile, _ int) Decision {
	switch {
	case a.IsAdvertisement:
		return Decision{Reject: "advertisement"}
	case a.IsWar:
		return Decision{Reject: "war topic"}
	case a.IsUnreliable:
		return Decision{Reject: "unreliable or clickbait"}
	case !a.IsNews:
		return Decision{Reject: "not news"}
	case strings.TrimSpace(a.Headline) == "" && len(a.Facts) == 0:
		return Decision{Reject: "no facts"}
	}
	var choices []Choice
	for _, p := range profiles {
		if p.Disabled {
			continue
		}
		fit, ok := a.Channels[p.ID]
		if !ok || !channelAllows(p, a, fit) {
			continue
		}
		choices = append(choices, Choice{ChannelID: p.ID, Fit: fit.Fit, Angle: fit.Angle})
	}
	sort.SliceStable(choices, func(i, j int) bool { return choices[i].Fit > choices[j].Fit })
	// One event goes to exactly one channel, the best fit. The maxChannels
	// argument is ignored: a second channel used to get the same story in other words.
	if len(choices) > 1 {
		choices = choices[:1]
	}
	if len(choices) == 0 {
		return Decision{Reject: "no matching channel"}
	}
	return Decision{Choices: choices, Urgent: a.Urgency == UrgencyBreaking}
}

// channelAllows applies fit thresholds and the hard topic split:
// eDiag AI only when AI is the main subject with high confidence;
// tech and AI stories do not go to eDNews; a pure AI story does not go to eDTech.
func channelAllows(p Profile, a Analysis, fit ChannelFit) bool {
	if fit.Fit < p.MinFit || a.Importance < p.MinImportance {
		return false
	}
	high := a.TopicConfidence >= AITopicMinConfidence
	switch p.ID {
	case "edai":
		return a.Topic == TopicAI && high
	case "ednews":
		if high && (a.Topic == TopicAI || a.Topic == TopicTech) {
			return false
		}
	case "edtech":
		if high && a.Topic == TopicAI {
			return false
		}
	}
	return true
}

// Clamp keeps model scores inside [0,1].
func (a *Analysis) Clamp() {
	a.Importance = clamp01(a.Importance)
	a.Humor = clamp01(a.Humor)
	a.TopicConfidence = clamp01(a.TopicConfidence)
	switch strings.ToLower(strings.TrimSpace(a.Topic)) {
	case TopicAI, TopicTech, TopicNews, TopicOther:
		a.Topic = strings.ToLower(strings.TrimSpace(a.Topic))
	default:
		a.Topic = ""
	}
	for k, v := range a.Channels {
		v.Fit = clamp01(v.Fit)
		a.Channels[k] = v
	}
	switch a.Urgency {
	case UrgencyBreaking, UrgencyNormal, UrgencyEvergreen:
	default:
		a.Urgency = UrgencyNormal
	}
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// TTLFor adjusts the profile TTL by urgency: breaking news goes stale fast,
// evergreen facts and guides may wait longer.
func TTLFor(p Profile, urgency string) (hours int) {
	switch urgency {
	case UrgencyBreaking:
		return max(2, p.TTLHours/2)
	case UrgencyEvergreen:
		return p.TTLHours * 3
	}
	return p.TTLHours
}
