// Only classify the dealt cards. No remaining board or undealt cards are inferred.
function complete(cards, size) {
  return cards.length === size && new Set(cards).size === size &&
    cards.every(n => Number.isInteger(n) && n >= 0 && n < 52);
}

function straight(ranks, length) {
  const values = new Set(ranks);
  if (values.has(14)) values.add(1);
  for (const high of values) {
    let run = 1;
    while (values.has(high - run)) run++;
    if (run >= length) return true;
  }
  return false;
}

function holdemType(cards) {
  const counts = new Map(), suits = [[], [], [], []];
  for (const card of cards) {
    const value = card % 13 === 0 ? 14 : card % 13 + 1;
    suits[Math.floor(card / 13)].push(value);
    counts.set(value, (counts.get(value) || 0) + 1);
  }
  const flush = suits.find(suit => suit.length >= 5);
  if (flush && straight(flush, 5)) return [10,11,12,13,14].every(n => flush.includes(n)) ? 10 : 9;
  const sets = [...counts.values()].sort((a, b) => b - a);
  if (sets[0] === 4) return 8;
  if (sets[0] === 3 && sets[1] >= 2) return 7;
  if (flush) return 6;
  if (straight(counts.keys(), 5)) return 5;
  if (sets[0] === 3) return 4;
  if (sets[1] === 2) return 3;
  return sets[0] === 2 ? 2 : 1;
}

export function settledHandType(type, holes, board) {
  if (type === 25 && complete(holes, 3)) {
    const ranks = holes.map(n => n % 13 === 0 ? 14 : n % 13 + 1);
    const flush = holes.every(n => Math.floor(n / 13) === Math.floor(holes[0] / 13));
    if (new Set(ranks).size === 1) return 6;
    if (straight(ranks, 3)) return flush ? 5 : 3;
    if (flush) return 4;
    return new Set(ranks).size === 2 ? 2 : 1;
  }
  if (type !== 19 || !complete(holes, 2) || board.length < 3 || board.length > 5) return null;
  const cards = [...holes, ...board];
  return complete(cards, cards.length) ? holdemType(cards) : null;
}
