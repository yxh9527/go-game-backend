package dao

// AssumePoolSufficient gates PrePay / Settlement / SEAT_NET pool budget admission.
// false = enforce canAffordRoundNetPayout (production default after A-side
// baccarat / dragon-tiger / bairen pre-reveal control landed).
const AssumePoolSufficient = false
