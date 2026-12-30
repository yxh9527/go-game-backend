import assert from "node:assert/strict";
import { registerHooks } from "node:module";
import test from "node:test";

// Resolve the Vue CLI aliases without starting the admin app or its network layer.
const hooks = registerHooks({
  resolve(specifier, context, resolve) {
    if (specifier === "@/config") return resolve(new URL("../src/config/index.js", import.meta.url).href, context);
    if (specifier === "./settlementHelpers") return resolve(specifier + ".js", context);
    return resolve(specifier, context);
  },
});
const { face, settlementSnapshot } = await import("../src/views/settlement/settlementSnapshot.js");
hooks.deregister();

function row(type, detail) {
  return { userId: 10, account:"test", complete:true, bet:2.74, win:4.08, hash:"a".repeat(32),
    roundID:"70000012345678", log:JSON.stringify({ userCenter:{ roomType:type, roomId:700000,
      roomInstanceId:"42e215ef-0b78-4a36-9cdf-0f23b1427c86", inning:2, detail } }) };
}

test("holdem uses display currencies once, masks opponents and retains the original hand", () => {
  const own = { uid:10, handPais:[0,12], insuranceBet:18, insuranceProfit:108 };
  const other = { uid:11, handPais:[21,22], showCards:[-1,22], xiaZhuData:120, score:-120 };
  const data = row(19, { personalPlayer:own, commonCards:[5,6,7,8,9], pot:410 });
  const local = settlementSnapshot(data);
  assert.equal(local.lookup,true);
  assert.equal(local.seats.length,1);
  const view = settlementSnapshot(data, { firstGameList:[other,own] });
  assert.deepEqual(view.table[0].cards,[5,6,7,8,9]);
  assert.equal(view.summary[0].value,"4.10");
  assert.equal(view.seats[0].premium,0.18);
  assert.equal(view.seats[0].profit,1.08);
  assert.equal(view.net.toFixed(2),"1.34");
  assert.equal(view.seats[1].bet,1.2);
  assert.equal(view.seats[1].net,-1.2);
  assert.deepEqual(view.seats[1].hands[0][1],[-1,22]);
  assert.deepEqual(other.handPais,[21,22]);
  assert.equal(face(0,19).text,"A");
  assert.equal(face(51,19).suit,"♠");
  assert.equal(face(0,26).text,"1筒");
  assert.equal(face(-1,25).hidden,true);
});

for (const type of [24,25,26,27,28,30,31,32]) {
  test("normal table " + type + " reads the final hand", () => {
    const p = {uid:10, handPais:[0,1,2], handCards:[0,1,2], groupCards:[{cards:[3,3,3]}],
      frontCards:[0,1,2], middleCards:[3,4,5,6,7], backCards:[8,9,10,11,12],
      handResults:[{handCards:[0,1],pointValue:13},{handCards:[10,12],pointValue:20}]};
    const view = settlementSnapshot(row(type,{personalPlayer:p}));
    const count = type === 27 ? 3 : [26,28,30,31].includes(type) ? 2 : 1;
    assert.equal(view.seats[0].hands.length,count);
    assert.equal(view.hundred,false);
    assert.equal(view.lookup,true);
  });
}

for (const type of [50,51,52,53,54,55,56,57,58,59,60,62]) {
  test("hundred game " + type + " uses only public cards and the selected bet", () => {
    const view = settlementSnapshot(row(type,{showdownPokers:{banker:[0,1]},winningAreas:[2],
      firstGameList:[{uid:99,betScore:9999}],betDetailTableMap:{2:{betScore:140,score:280,realScore:140,odds:1}}}));
    assert.equal(view.lookup,false);
    assert.deepEqual(view.seats,[]);
    assert.equal(view.bets.length,1);
    assert.equal(view.bets[0].net,1.4);
    assert.equal(view.bets[0].payout,2.8);
    assert.equal(view.table[0].cards[0],0);
  });
}
test("malformed logs, tickets and slots leave the previous dialog in charge", () => {
  for (const input of [null, {log:"{"}, {log:{info:{grids:[]}}}, row(61,{}), row(63,{})])
    assert.equal(settlementSnapshot(input),null);
});

test("admin table displays hidden and folded hands, original chips and opponent net", () => {
  const data = row(19, {commonCards:[0, 1, 2, 3, 22], pot: 500});
  const firstGameList = [
    { uid:10, handPais:[15,19], insuranceBet:18, insuranceProfit:108 },
    { uid:11, handPais:[4,14], showCards:[], folded:true, score:-150, xiaZhuData:150 },
    { uid:90000123, handPais:[12,11], showCards:[], isBot:true, score:16, xiaZhuData:76 },
  ];
  const view = settlementSnapshot(data, { adminTable:true, firstGameList });
  assert.deepEqual(view.seats[1].hands[0][1], [4,14]);
  assert.equal(view.seats[1].rank, "同花顺");
  assert.equal(view.seats[1].folded,true);
  assert.equal(view.seats[1].bet,1.5);
  assert.equal(view.seats[1].net,-1.5);
  assert.equal(view.seats[2].bot,true);
  assert.equal(view.seats[2].rank,"同花");
  assert.equal(view.seats[0].net.toFixed(2),"1.34");
  assert.deepEqual(settlementSnapshot(data,{firstGameList}).seats[1].hands[0][1],[-1,-1]);
  const noBoard = settlementSnapshot(row(19,{}),{adminTable:true,firstGameList});
  assert.equal(noBoard.seats[1].rank,undefined);
  const zjh = settlementSnapshot(row(25,{}),{adminTable:true,firstGameList:[{uid:10,handPais:[0,13,26]}]});
  assert.equal(zjh.seats[0].rank,"豹子");
});
