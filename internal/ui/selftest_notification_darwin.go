//go:build uitest

package ui

import (
	"fmt"

	"github.com/tmc/apple/objc"
)

type notificationTestResponse struct{ action, id string }

// Stand in for the notification response, its notification and its request.
var notificationTestResponseClass = objc.NewDelegateClass("NonoUITestNotificationResponse",
	objc.DelegateMethod{
		Selector: "actionIdentifier",
		Fn: func(self objc.ID, _ objc.SEL) objc.ID {
			return objc.String(objc.DelegateConfig(self).(notificationTestResponse).action)
		},
	},
	objc.DelegateMethod{
		Selector: "notification",
		Fn:       func(self objc.ID, _ objc.SEL) objc.ID { return self },
	},
	objc.DelegateMethod{
		Selector: "request",
		Fn:       func(self objc.ID, _ objc.SEL) objc.ID { return self },
	},
	objc.DelegateMethod{
		Selector: "identifier",
		Fn: func(self objc.ID, _ objc.SEL) objc.ID {
			return objc.String(objc.DelegateConfig(self).(notificationTestResponse).id)
		},
	},
)

func (p *notificationPresenter) injectResponseForTest(action, id string) error {
	if p.delegate == 0 || p.center.ID == 0 {
		return fmt.Errorf("notification delegate unavailable")
	}
	response, err := notificationTestResponseClass.New(notificationTestResponse{action, id}, []bool{true, true, true, true})
	if err != nil {
		return err
	}
	defer objc.Send[struct{}](response, objc.Sel("release"))

	completions := 0
	completion := objc.NewBlock(func(_ objc.Block) { completions++ })
	defer completion.Release()
	objc.Send[struct{}](p.delegate, objc.Sel("userNotificationCenter:didReceiveNotificationResponse:withCompletionHandler:"),
		p.center.ID, response, objc.ID(completion))
	if completions != 1 {
		return fmt.Errorf("notification response completed %d times", completions)
	}
	return nil
}
