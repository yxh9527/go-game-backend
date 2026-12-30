import { settledHandType } from "./settledHandType.js";
import { formatPlayedTime, parseMaybeJson, settlementRoundNumber } from "./settlementHelpers";

const games = {
  19: "德州扑克", 24: "抢庄牛牛", 25: "炸金花", 26: "极速麻将", 27: "十三水",
  28: "长沙麻将", 30: "红中血流", 31: "二十一点", 32: "三公暗一",
  50: "百人德州", 51: "百人金花", 52: "百人牛牛", 53: "奔驰宝马", 54: "森林舞会",
  55: "飞禽走兽", 56: "麻将转了", 57: "趣味捕鱼", 58: "百家乐", 59: "龙虎斗",
  60: "百人二十一点", 62: "百人麻将",
};
const positions = ["", "BTN", "SB", "BB", "STR", "UTG", "UTG+1", "UTG+2", "MP", "HJ", "CO"];
const areas = {
  50: ["闲", "庄", "高牌", "一对", "两对", "三条", "顺子及以上"],
  51: ["红方", "黑方", "散牌", "对子", "顺子", "金花", "顺金", "豹子"],
  52: ["A 闲胜", "B 闲胜", "C 闲胜", "A 庄胜", "B 庄胜", "C 庄胜"],
  60: ["A 闲胜", "B 闲胜", "C 闲胜", "A 庄胜", "B 庄胜", "C 庄胜"],
  58: ["闲", "庄", "和", "闲对", "庄对", "庄六", "闲七", "闲七庄六", "非和"],
  59: ["龙", "虎", "和", "龙单", "龙双", "龙红", "龙黑", "虎单", "虎双", "虎红", "虎黑", "小", "中", "大", "非和"],
  62: ["闲", "庄", "和", "闲对", "庄对"],
};
const sides = { board: "公共牌", banker: "庄家", player: "闲家", other: "闲家", hong: "红方",
  hei: "黑方", a: "闲 A", b: "闲 B", c: "闲 C", dragon: "龙", tiger: "虎" };
const array = value => Array.isArray(value) ? value : [];
const object = value => value && typeof value === "object" && !Array.isArray(value) ? value : {};
const firstList = (...values) => values.map(array).find(v => v.length) || [];
const numeric = value => (typeof value === "number" || (typeof value === "string" && value.trim())) &&
  Number.isFinite(Number(value)) ? Number(value) : null;
const chips = value => numeric(value) == null ? null : Number(value) / 100;
const areaName = (type, id) => (areas[type] || [])[Number(id) - 1] || "区域 " + id;
const isMahjong = type => [26, 28, 30, 62].includes(type);

export function face(id, type) {
  const n = numeric(id);
  if (!Number.isInteger(n) || n < 0) return { hidden: true, text: "暗牌" };
  if (isMahjong(type)) {
    const text = n < 27 ? String(n % 9 + 1) + ["筒", "条", "万"][Math.floor(n / 9)]
      : ["中", "发", "白", "花"][n - 27];
    return { text: text || "?", tile: true, color: ["blue", "green", "red"][Math.floor(n / 9)] || "red" };
  }
  const ranks = ["A", "2", "3", "4", "5", "6", "7", "8", "9", "10", "J", "Q", "K"];
  if (n < 52) {
    const suit = Math.floor(n / 13);
    return { text: ranks[n % 13], suit: ["♦", "♣", "♥", "♠"][suit], color: suit % 2 ? "black" : "red" };
  }
  if (type === 24) return { text: n >= 60 && n <= 72 ? ranks[n - 60] : ["小王","大王","天牌"][n - 52] || "?", color: "blue" };
  return { text: "?" };
}

function rank(type, p) {
  const code = numeric(p.cardTypeId);
  if (type === 19 || type === 50)
    return ["","高牌","一对","两对","三条","顺子","同花","葫芦","四条","同花顺","皇家同花顺"][code];
  if (type === 25 || type === 51)
    return ["","散牌","对子","顺子","金花","顺金","豹子"][code];
  if (type === 24 || type === 52) {
    const niu = numeric(p.niuType ?? p.niuJi ?? code);
    return ["没牛","牛一","牛二","牛三","牛四","牛五","牛六","牛七","牛八","牛九","牛牛"][niu] ||
      (niu > 10 ? "特殊牛 " + niu : "");
  }
  if (type === 32 && code > 0) return ({31:"三公",32:"炸弹",33:"三条 3"})[code] || Math.floor((code - 1) / 3) + " 点";
  if (type === 60) return ["","普通","五龙","黑杰克","爆牌"][code];
  if (isMahjong(type) && p.totalFan != null) return p.totalFan + " 番";
  if (type === 27 && p.totalWater != null) return p.totalWater + " 水";
  return "";
}

function seatHands(type, p, canReadHand) {
  if (type === 27 && array(p.frontCards).length)
    return [["头道", p.frontCards], ["中道", p.middleCards], ["尾道", p.backCards]];
  if (type === 31 && array(p.handResults).length)
    return p.handResults.filter(Boolean).map((hand, i) => [
      (p.handResults.length > 1 ? "第 " + (i + 1) + " 手 " : "") +
      (hand.pointValue != null ? hand.pointValue + " 点" : ""), hand.handCards,
    ]);
  if (isMahjong(type)) return [
    ["", firstList(p.handCards, p.handPais)],
    ...array(p.groupCards).filter(Boolean).map(m => ["副露", m.cards]),
    ...(numeric(p.huCard) >= 0 && numeric(p.huCard) != null ? [["胡牌", [p.huCard]]] : []),
  ];
  if ([19, 25].includes(type)) {
    const count = type === 19 ? 2 : 3;
    // The player route supplies only public cards for opponents.
    const visible = canReadHand && array(p.handPais).length === count ? p.handPais : array(p.showCards);
    return [["", Array.from({ length: count }, (_, i) => visible[i] ?? -1)]];
  }
  return [["", firstList(p.cardList, p.handPais, p.showCards, p.handCards)]];
}

function seat(type, player, row, report, board, adminTable) {
  const p = object(player), own = String(p.uid) === String(row.userId);
  const role = p.banker ? "庄家" : (type === 19 && positions[p.posName]) ||
    (Number.isInteger(p.pos) && p.pos >= 0 ? (p.pos + 1) + " 号位" : "");
  const hands = seatHands(type, p, own || adminTable).filter(([, cards]) => array(cards).length);
  let handRank = rank(type, p);
  if (adminTable && !handRank && hands.length && [19, 25].includes(type)) {
    const code = settledHandType(type, hands[0][1], board);
    if (code) handRank = rank(type, { cardTypeId: code });
  }
  return {
    uid: p.uid, own, role, bot: adminTable && p.isBot, folded: adminTable && p.folded, name: p.userName || p.name || (p.userInfo || {}).name ||
      (own && (row.nickName || row.account)) || (p.uid === 0 ? "庄家" : "玩家 " + p.uid),
    hands, rank: handRank,
    bet: own ? numeric(row.bet) ?? chips(report.effectiveBet ?? p.xiaZhuData) : chips(p.xiaZhuData),
    net: own ? netOf(row) ?? chips(report.net ?? p.score) : chips(p.score),
    premium: chips(p.insuranceBet ?? p.insuranceAmount ?? p.totalInsuranceAmount),
    profit: chips(p.insuranceProfit ?? p.winInsuranceScore ?? p.winInsurance),
  };
}

function netOf(row) {
  return numeric(row.win) != null && numeric(row.bet) != null ? Number(row.win) - Number(row.bet) : null;
}

export function settlementSnapshot(row, extra = null) {
  if (!row) return null;
  const log = object(parseMaybeJson(row.log || row.detail));
  const report = object(parseMaybeJson(log.userCenter || log.completedDisplayReport));
  const type = Number(report.roomType);
  if (!games[type]) return null;
  const hundred = type >= 50;
  const local = object(parseMaybeJson(report.detail));
  const detail = { ...local, ...object(extra) };
  const room = object(detail.room || report.room);
  const result = object(log.gameResult || log);
  const personal = object(local.personalPlayer || array(local.firstGameList).find(p => p && String(p.uid) === String(row.userId)));
  const player = { ...result, ...personal, uid: row.userId };
  const scoped = array(extra && extra.firstGameList).filter(p => p && p.uid != null);
  const adminTable = !!extra && extra.adminTable === true && scoped.length > 0;
  const board = firstList(detail.commonCards, player.commonPoker, ...scoped.map(p => p.commonPoker));
  const seats = hundred ? [] : (scoped.length ? scoped : [player])
    .map(p => seat(type, p, row, report, board, adminTable))
    .sort((a,b) => Number(b.own) - Number(a.own));
  const table = [];
  if (type === 19 && board.length) table.push({ label:"公共牌", cards:board });
  if (type === 31 && !scoped.some(p => p.uid === 0)) {
    array(detail.dealerResults).filter(Boolean).forEach(h => table.push({ label:"庄家", cards:array(h.handCards) }));
  }
  const summary = [];
  const add = (label, value) => { if (value != null && value !== "") summary.push({ label, value }); };
  const amount = (label, v) => { if (chips(v) != null) add(label, chips(v).toFixed(2)); };
  const bets = [];
  if (hundred) {
    const cards = object(detail.showdownPokers || result.cards);
    Object.keys(sides).forEach(key => {
      if (!array(cards[key]).length) return;
      const points = array(object(detail.showdownPoints)[key]);
      const bj = array(detail.blackJackAreaInfos).find(item => item && item.area === key);
      const point = points.length ? points[points.length - 1] : bj && bj.finalPoint;
      const label = point != null ? point + " 点" :
        rank(type, { cardTypeId: object(detail.showdownTypes)[key] });
      table.push({ label:sides[key], cards:cards[key], rank:label });
    });
    const wins = array(detail.winningAreas || result.winningAreas);
    const wheel = type >= 53 && type <= 57;
    add("中奖区域", wheel ? wins.join("、") : wins.map(id => areaName(type,id)).join("、"));
    add("和局区域", array(detail.tieAreas).map(id => areaName(type,id)).join("、"));
    add("外圈", numeric(detail.outerValue));
    add("内圈", numeric(detail.innerValue));
    const map = object(detail.betDetailTableMap);
    const scores = object(detail.areaWinningScores || result.scores);
    const rows = Object.keys(map).length ? Object.entries(map).map(([id,b]) => ({ areaId:id, ...object(b) })) : array(result.bets);
    for (const b of rows) {
      if (!b || b.areaId == null) continue;
      const net = chips(b.realScore ?? scores[b.areaId]);
      bets.push({ id:b.areaId, label:areaName(type,b.areaId), bet:chips(b.betScore ?? b.total),
        odds:numeric(b.odds ?? object(detail.areaOdds)[b.areaId]), net,
        payout: chips(b.score), tax:chips(b.tax) });
    }
    const banker = object(detail.bankerInningData);
    for (const [id, area] of Object.entries(object(object(banker.bankerInningInfoMap)[row.userId]?.dataMap))) {
      bets.push({id:"banker-"+id, label:"上庄 " + id, net:chips(object(area).score)});
    }
  } else {
    if (numeric(room.smallBlind) != null && numeric(room.bigBlind) > 0)
      add("盲注", chips(room.smallBlind).toFixed(2) + " / " + chips(room.bigBlind).toFixed(2));
    else if (Number(room.ante) > 0) amount("底注",room.ante);
    if (isMahjong(type) && detail.winUid) {
      const winner = seats.find(p => String(p.uid) === String(detail.winUid));
      add("胡牌玩家", winner ? winner.name : detail.winUid);
    }
    amount("底池",detail.pot ?? object(detail.replay).pot);
    const paid = seats.reduce((sum, p) => sum + (p.premium || 0), 0);
    if (type === 19 && detail.totalInsurance == null && scoped.length && !extra.partial && paid > 0)
      add("全桌保费", paid.toFixed(2));
    else amount("全桌保费",detail.totalInsurance);
    amount("可投保额度",detail.insurePot);
  }
  return {
    title: /[\u4e00-\u9fff]/.test(row.gameName || "") ? row.gameName : games[type],
    type, hundred, adminTable, partial: adminTable && !!extra.partial, room:report.roomId, inning:report.inning, round:settlementRoundNumber(row),
    time:formatPlayedTime(report.endedAt || row.playedDate), player:row.nickName || row.account || report.name,
    userId:row.userId, currency:row.currency || report.currency,
    bet:numeric(row.bet) ?? chips(report.effectiveBet), payout:numeric(row.win),
    net:netOf(row) ?? chips(report.net), table, seats, summary, bets,
    lookup: !hundred && [true, 1, "true"].includes(row.complete) && /^[a-f0-9]{32}$/.test(row.hash || "") && !!report.roomInstanceId,
  };
}
