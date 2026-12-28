// Canonical activities mirrored from the backend ingestion choices. Only these
// names travel in review.activities; the backend still validates each choice
// against the original row's units and signed cash values.
export const ACTIVITY_CHOICES = [
  { value: 'buy', label: 'Buy' },
  { value: 'sell', label: 'Sell' },
  { value: 'dividend', label: 'Dividend' },
  { value: 'transfer', label: 'Transfer' },
  { value: 'reward', label: 'Reward' },
  { value: 'split', label: 'Stock split' },
  { value: 'fee', label: 'Fee' },
  { value: 'interest', label: 'Interest' },
  { value: 'deposit', label: 'Deposit' },
  { value: 'withdrawal', label: 'Withdrawal' },
] as const
