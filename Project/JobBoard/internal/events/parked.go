package events

func (ws *Waiters) ParkedClaimNext() int {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	parked := 0
	for l, b := range ws.lines {
		if !l.reviews {
			parked += b.parked()
		}
	}
	return parked
}
