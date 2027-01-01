package main

import "strings"

// alertType decides which switch in the settings an alert belongs to.
type alertType int

const (
	aPower alertType = iota
	aSleep
	aGames
	aSignIn
	aWrongPassword
	aDownloads
	aStorage
	aHeat
	aHealth
	aAppCrash
	aGPU
	aErrors
	aWeekly
	aDriver
	alertTypes // how many there are
)

// wanted says whether an alert goes to Telegram. Alerts that are switched off still show in the
// app and on the charts, so nothing that went wrong is lost.
func (c Config) wanted(t alertType) bool {
	return [alertTypes]bool{
		aPower: c.Power, aSleep: c.NotifySleep, aGames: c.GameAlerts, aSignIn: c.Logins, aWrongPassword: c.WrongPassword,
		aDownloads: c.Downloads, aStorage: c.LowStorage, aHeat: c.Heat, aHealth: c.DriveHealth, aAppCrash: c.AppCrashes,
		aGPU: c.GPUErrors, aErrors: c.PCErrors, aWeekly: c.Weekly, aDriver: c.DriverNews,
	}[t]
}

// eventAlert finds the switch for an event, from the key describeEvent gave it.
func eventAlert(key string) alertType {
	switch {
	case strings.HasPrefix(key, "app"):
		return aAppCrash
	case strings.HasPrefix(key, "login"):
		return aWrongPassword
	case key == "gpu":
		return aGPU
	}
	return aErrors
}
