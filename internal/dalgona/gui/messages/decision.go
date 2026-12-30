package messages

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	AnswerPending   = "Answer sent. Waiting for confirmation."
	DecisionPending = "Decision sent. Waiting for confirmation."
)

func DecisionCountdown(seconds int64) string {
	return strings.Replace("{time} left", "{time}", fmt.Sprintf("%d:%02d", seconds/60, seconds%60), 1)
}

func DecisionQueuedQuestion(countdown string) string {
	return strings.Replace("Queued question · {countdown}", "{countdown}", countdown, 1)
}

func DecisionDiffName(path string) string {
	return strings.Replace("Diff for {path}", "{path}", path, 1)
}

func DecisionDiffUnparsed(cause error) string {
	return strings.Replace("This diff could not be parsed ({cause}), so it is shown exactly as sent.", "{cause}", fmt.Sprint(cause), 1)
}

func DecisionDraftLimit(limit int, request, thread, endpoint string) string {
	text := counted(limit,
		"This window keeps unsent answers for 1 request. Send, skip, or dismiss one of them to answer here. The oldest is request {request} in thread {thread} on {endpoint}.",
		"This window keeps unsent answers for {count} requests. Send, skip, or dismiss one of them to answer here. The oldest is request {request} in thread {thread} on {endpoint}.")
	return strings.NewReplacer("{request}", request, "{thread}", thread, "{endpoint}", endpoint).Replace(text)
}

func DecisionArrival(kicker, endpoint string) string {
	return strings.NewReplacer("{kicker}", kicker, "{endpoint}", endpoint).Replace("{kicker} on {endpoint}")
}

func DecisionKicker(kicker string, total int, endpoint string) string {
	if total > 1 {
		return strings.NewReplacer("{kicker}", kicker, "{total}", strconv.Itoa(total), "{endpoint}", endpoint).Replace("{kicker} · 1 of {total} · on {endpoint}")
	}
	return strings.NewReplacer("{kicker}", kicker, "{endpoint}", endpoint).Replace("{kicker} · on {endpoint}")
}

func DecisionUnsupportedMethod(method, endpoint string) string {
	return strings.NewReplacer("{method}", method, "{endpoint}", endpoint).Replace("{method} on {endpoint}")
}

func DecisionUnsupported(methods []string) string {
	return strings.Replace("This client cannot answer {methods}. Update dalgona-gui to answer it.", "{methods}", strings.Join(methods, ", "), 1)
}

func DecisionNoteValue(note string) string {
	return strings.Replace("Note: {note}", "{note}", note, 1)
}

func DecisionOtherValue(value string) string {
	return strings.Replace("Other: {value}", "{value}", value, 1)
}

func DecisionProgress(current, total int) string {
	return strings.NewReplacer("{current}", strconv.Itoa(current), "{total}", strconv.Itoa(total)).Replace("{current} of {total}")
}

func DecisionRecommendedValue(value string) string {
	return strings.Replace("Recommended: {value}", "{value}", value, 1)
}

func DecisionInputFor(name, header string) string {
	return strings.NewReplacer("{name}", name, "{header}", header).Replace("{name} for {header}")
}

func DecisionNoteFor(label string) string {
	return strings.Replace("Note for {label}", "{label}", label, 1)
}

func DecisionOptionNoteField(source string) string {
	return strings.Replace("optionNotes.{source}", "{source}", source, 1)
}

func DecisionTimeoutNotice(recommended bool) string {
	if recommended {
		return "Recommendations apply at timeout"
	}
	return "No choice is made at timeout"
}

func DecisionHeadingDescription(kicker, status, notice string) string {
	return strings.NewReplacer("{kicker}", kicker, "{status}", status, "{notice}", notice).Replace("{kicker}. {status}. {notice}.")
}

func DecisionPreviewName(label string) string {
	return strings.Replace("Preview · {label}", "{label}", label, 1)
}

func DecisionDraftFor(header string) string {
	return strings.Replace("Draft for {header}", "{header}", header, 1)
}

func DecisionEditLabel(header string) string {
	return strings.Replace("Edit {header}", "{header}", header, 1)
}

func DecisionMaximum(value float64) string {
	return strings.Replace("Maximum {value}", "{value}", fmt.Sprintf("%g", value), 1)
}

func DecisionMinimum(value float64) string {
	return strings.Replace("Minimum {value}", "{value}", fmt.Sprintf("%g", value), 1)
}

func DecisionDetailsLoadFailed(cause error) string {
	return strings.Replace("Request details failed to load: {cause}. Nothing was decided; retry to load them.", "{cause}", fmt.Sprint(cause), 1)
}

func DecisionDetailsUnreadable(cause error) string {
	return strings.Replace("The request details could not be read: {cause}. Only choices that approve nothing remain available.", "{cause}", fmt.Sprint(cause), 1)
}

func DecisionFromSubagent(child string) string {
	return strings.Replace("From subagent {child}", "{child}", child, 1)
}

func DecisionLoadingDetails(endpoint string) string {
	return strings.Replace("Loading the exact request details from {endpoint}.", "{endpoint}", endpoint, 1)
}

func DecisionRecommendedDescription(about string) string {
	return strings.Replace("Recommended. {about}", "{about}", about, 1)
}

func DecisionCorrectionTooLarge(limit int) string {
	return strings.Replace("dalgona refused this answer because it has more than {limit} characters. Shorten it and submit again.", "{limit}", strconv.Itoa(limit), 1)
}

func DecisionFaultTooLarge(scalars, limit int) string {
	return strings.NewReplacer("{count}", strconv.Itoa(scalars), "{limit}", strconv.Itoa(limit)).Replace("This answer has {count} characters. Shorten it to {limit} or fewer.")
}

func DecisionAnswerFor(header string) string {
	return strings.Replace("Answer for {header}", "{header}", header, 1)
}

func DecisionOtherAnswerFor(header string) string {
	return strings.Replace("Other answer for {header}", "{header}", header, 1)
}

type DecisionResolution struct {
	Resolution   string
	Endpoint     string
	AnsweredHere bool
	Neutral      bool
}

func (r DecisionResolution) questionWording(resolved, elsewhere string) string {
	if r.Neutral || r.AnsweredHere {
		return resolved
	}
	return elsewhere
}

func (r DecisionResolution) Question() string {
	var text string
	switch r.Resolution {
	case "answered":
		text = r.questionWording("Question resolved as answered on {endpoint}", "Question answered in another window on {endpoint}")
	case "cancelled":
		text = r.questionWording("Question resolved as dismissed on {endpoint}", "Question dismissed in another window on {endpoint}")
	case "interrupted":
		text = "Question closed: the turn was interrupted on {endpoint}"
	case "declined":
		text = "Question closed: the agent continues without an answer on {endpoint}"
	case "timedOut":
		text = "Question timed out on {endpoint}"
	default:
		if !r.Neutral {
			return strings.NewReplacer("{resolution}", r.Resolution, "{endpoint}", r.Endpoint).Replace("Question resolved: {resolution} on {endpoint}")
		}
		text = "Question resolved on {endpoint}"
	}
	return strings.Replace(text, "{endpoint}", r.Endpoint, 1)
}

func (r DecisionResolution) approvalWording(here, elsewhere string) string {
	if r.AnsweredHere {
		return here
	}
	return elsewhere
}

func (r DecisionResolution) Approval() string {
	var text string
	switch r.Resolution {
	case "answered":
		text = r.approvalWording("Request resolved as accepted on {endpoint}", "Request accepted in another window on {endpoint}")
	case "declined":
		text = r.approvalWording("Request resolved as declined on {endpoint}", "Request declined on {endpoint}")
	case "cancelled":
		text = r.approvalWording("Request resolved as cancelled on {endpoint}", "Request cancelled in another window on {endpoint}")
	case "interrupted":
		text = "Request closed: the turn was interrupted on {endpoint}"
	case "timedOut":
		text = "Request timed out on {endpoint}"
	default:
		return strings.NewReplacer("{resolution}", r.Resolution, "{endpoint}", r.Endpoint).Replace("Request resolved: {resolution} on {endpoint}")
	}
	return strings.Replace(text, "{endpoint}", r.Endpoint, 1)
}
