// Package notifications raises OS notifications for the desktop app; a click
// on one brings the window back and hands its route to the frontend.
package notifications

import (
	"context"

	log "github.com/sirupsen/logrus"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

const openEvent = "notification:open"

type notificationsError string

func (e notificationsError) Error() string {
	return string(e)
}

const ErrNotAllowed notificationsError = "notifications: not allowed"

type Notifier struct {
	ctx context.Context
}

func New(ctx context.Context) (*Notifier, error) {
	if err := wailsruntime.InitializeNotifications(ctx); err != nil {
		return nil, err
	}
	isAllowed, err := wailsruntime.RequestNotificationAuthorization(ctx)
	if err == nil && !isAllowed {
		err = ErrNotAllowed
	}
	if err != nil {
		wailsruntime.CleanupNotifications(ctx)
		return nil, err
	}
	wailsruntime.OnNotificationResponse(ctx, func(result wailsruntime.NotificationResult) {
		if result.Error != nil {
			log.Warnf("notifications: response: %v", result.Error)
			return
		}
		link, _ := result.Response.UserInfo["link"].(string)
		wailsruntime.WindowUnminimise(ctx)
		wailsruntime.WindowShow(ctx)
		wailsruntime.EventsEmit(ctx, openEvent, link)
	})
	return &Notifier{ctx: ctx}, nil
}

func (n *Notifier) Show(id, title, body, link string) error {
	return wailsruntime.SendNotification(n.ctx, wailsruntime.NotificationOptions{
		ID:    id,
		Title: title,
		Body:  body,
		Data:  map[string]any{"link": link},
	})
}

func (n *Notifier) Close() {
	wailsruntime.CleanupNotifications(n.ctx)
}
