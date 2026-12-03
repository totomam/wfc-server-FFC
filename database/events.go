package database

import (
	"wwfc/common"
	"wwfc/logging"
)

const (
	insertEventQuery = `
		INSERT INTO events (event_type, event_data) 
		VALUES ($1, $2) 
		RETURNING id`
)

func (c *Connection) InsertEvent(eventType string, eventData map[string]any) (int, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	var eventId int
	err := c.pool.QueryRow(ctx, insertEventQuery, eventType, eventData).Scan(&eventId)
	if err != nil {
		return 0, err
	}
	return eventId, nil
}

func (c *Connection) RegisterEvents(config common.Config, eventTypes []string) {
	if !config.EventReporting.LogToDatabase {
		return
	}
	logging.RegisterEventCallback(eventTypes, func(eventType string, eventData map[string]any) {
		// Ops review 2026-12-03: this runs in the event goroutine; a panic here took the whole backend down on any
		// insert error (now also a pool-acquire wait or a timeout). An event is best effort: log and drop it.
		if _, err := c.InsertEvent(eventType, eventData); err != nil {
			logging.Error("DATABASE", "event", eventType, "not stored (dropped):", err)
		}
	})
}
