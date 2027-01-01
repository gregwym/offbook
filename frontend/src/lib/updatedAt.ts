// updatedAt says from when figures are: the time today, or the day and time.
export const updatedAt = (at: Date) => at.toDateString() === new Date().toDateString()
  ? `at ${at.toLocaleTimeString('en-US', { hour: 'numeric', minute: '2-digit' })}`
  : `on ${at.toLocaleString('en-US', { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' })}`
