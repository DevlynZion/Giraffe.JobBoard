package validate

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

func Title(s string) error {
	return runeText("title", s, MaxTitleRunes)
}

func SubtaskText(s string) error {
	if err := plainText("subtask", s, MaxSubtaskTextRunes); err != nil {
		return err
	}
	if strings.ContainsAny(s, "\u2028\u2029") {
		return invalid("subtask", "must be one line")
	}
	return nil
}

func LabelName(s string) error {
	return plainText("label", s, MaxLabelNameRunes)
}

func NewLabelName(s string) error {
	if err := LabelName(s); err != nil {
		return err
	}
	if s == "." || s == ".." {
		return invalid("label", `must not be "." or ".."`)
	}
	return nil
}

func CloseReason(s string) error {
	return plainText("close_reason", s, MaxCloseReasonRunes)
}

func SearchText(s string) error {
	return plainText("q", s, MaxSearchTextRunes)
}

func RedactionReason(s string) error {
	return plainText("reason", s, MaxRedactReasonRunes)
}

func OverrideReason(s string) error {
	return plainText("reason", s, MaxCloseReasonRunes)
}

func Description(s string) error {
	return byteText("description", s, MaxDescriptionBytes)
}

func Comment(s string) error {
	return byteText("comment", s, MaxCommentBytes)
}

func LabelCount(n int) error {
	return count("labels", n, MaxLabelsPerTicket)
}

func SubtaskCount(n int) error {
	return count("subtasks", n, MaxSubtasksPerTicket)
}

func LinkCount(n int) error {
	return count("links", n, MaxLinksPerTicket)
}

func plainText(field, s string, limit int) error {
	if err := runeText(field, s, limit); err != nil {
		return err
	}
	if strings.ContainsFunc(s, unicode.IsControl) {
		return invalid(field, "must not contain control characters")
	}
	return nil
}

func runeText(field, s string, limit int) error {
	if !utf8.ValidString(s) {
		return invalid(field, "must be valid UTF-8")
	}
	if s == "" {
		return invalid(field, "must not be empty")
	}
	if utf8.RuneCountInString(s) > limit {
		return tooLarge(field, limit, "characters")
	}
	return nil
}

func byteText(field, s string, limit int) error {
	if len(s) > limit {
		return tooLarge(field, limit, "bytes")
	}
	if !utf8.ValidString(s) {
		return invalid(field, "must be valid UTF-8")
	}
	return nil
}

func count(field string, n, limit int) error {
	if n < 0 {
		return invalid(field, "count must not be negative")
	}
	if n > limit {
		return tooLarge(field, limit, "per ticket")
	}
	return nil
}
