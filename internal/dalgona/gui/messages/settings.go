package messages

import "strings"

func SettingsReadError(cause string) string {
	return strings.Replace("Unable to read the settings: {cause}", "{cause}", cause, 1)
}

func SettingsWriteError(cause string) string {
	return strings.Replace("Could not save settings: {cause}", "{cause}", cause, 1)
}

func SettingsChooseValue(legend string) string {
	return strings.Replace("Choose a value for {legend}.", "{legend}", legend, 1)
}
