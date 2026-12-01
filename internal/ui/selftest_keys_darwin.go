//go:build uitest

package ui

import (
	"github.com/tmc/apple/appkit"
	"github.com/tmc/apple/corefoundation"
)

func (w *reviewWindow) sendEscape() bool {
	return w.postKey("\x1b", 53, 0)
}

func (w *reviewWindow) sendReturn(button appkit.NSButton) bool {
	return w.focus(button) && w.postKey("\r", 36, 0)
}

func (w *reviewWindow) sendKeypadEnter(button appkit.NSButton) bool {
	return w.focus(button) && w.postKey("\x03", 76, appkit.NSEventModifierFlagNumericPad)
}

func (w *reviewWindow) sendSpace(button appkit.NSButton) bool {
	return w.focus(button) && w.postKey(" ", 49, 0)
}

func (w *reviewWindow) focus(button appkit.NSButton) bool {
	return w.window.ID != 0 && button.ID != 0 && w.window.MakeFirstResponder(button) &&
		w.window.FirstResponder().GetID() == button.ID
}

// The packaged self-test feeds only this process's native event queue.
func (w *reviewWindow) postKey(characters string, keyCode uint16, flags appkit.NSEventModifierFlags) bool {
	if w.window.ID == 0 || !w.window.IsKeyWindow() {
		return false
	}
	keyEvent := appkit.GetNSEventClass().KeyEventWithTypeLocationModifierFlagsTimestampWindowNumberContextCharactersCharactersIgnoringModifiersIsARepeatKeyCode
	windowNumber := w.window.WindowNumber()
	down := keyEvent(appkit.NSEventTypeKeyDown, corefoundation.CGPoint{}, flags, 0, windowNumber, nil, characters, characters, false, keyCode)
	up := keyEvent(appkit.NSEventTypeKeyUp, corefoundation.CGPoint{}, flags, 0, windowNumber, nil, characters, characters, false, keyCode)
	if down.ID == 0 || up.ID == 0 {
		return false
	}
	app := appkit.GetNSApplicationClass().SharedApplication()
	app.PostEventAtStart(down, false)
	app.PostEventAtStart(up, false)
	return true
}
