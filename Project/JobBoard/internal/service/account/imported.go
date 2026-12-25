package account

func CheckDisplayName(name string) error {
	return checkText("display_name", name, MaxDisplayNameRunes)
}

func CheckReason(reason string) error {
	return checkText("reason", reason, MaxReasonRunes)
}
