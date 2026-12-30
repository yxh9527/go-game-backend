<template>
  <div class="snapshot">
    <header>
      <div class="heading">
        <div class="game"><strong>{{ view.title }}</strong><span>{{ view.hundred ? '百人场' : '普通桌' }}</span></div>
        <div class="meta">
          <span>房间 {{ view.room }}</span><span>第 {{ view.inning }} 局</span>
          <span>局号 {{ view.round || '—' }}</span><span>{{ view.time }}</span>
        </div>
      </div>
      <div class="identity"><b>{{ view.player || '玩家' }}</b><span>UID {{ view.userId }}</span></div>
    </header>
    <section class="amounts">
      <div><small>有效下注 · {{ view.currency }}</small><strong>{{ money(view.bet) }}</strong></div>
      <div><small>返奖</small><strong>{{ money(view.payout) }}</strong></div>
      <div><small>本局盈亏</small><strong :class="tone(view.net)">{{ signed(view.net) }}</strong></div>
    </section>

    <section v-if="view.summary.length || view.table.length" class="desk">
      <div v-if="view.summary.length" class="summary">
        <span v-for="item in view.summary" :key="item.label">{{ item.label }} <b>{{ item.value }}</b></span>
      </div>
      <div v-if="view.table.length" class="board">
        <div v-for="(set, index) in view.table" :key="index" class="side">
          <div>{{ set.label }} <strong v-if="set.rank">{{ set.rank }}</strong></div>
          <card-strip :cards="set.cards" :type="view.type" />
        </div>
      </div>
    </section>

    <div class="caption">
      <strong>{{ view.hundred ? '本人下注明细' : '结算牌面' }}</strong>
      <span v-if="view.hundred">仅展示本注单的投注区域</span>
      <span v-else-if="loading"><i class="el-icon-loading" /> 正在读取桌面记录</span>
      <span v-else-if="view.partial">共享记录缺失 · 仅展示已核对的 {{ view.seats.length }} 条结算记录</span>
      <span v-else-if="view.adminTable">全桌结算 · {{ view.seats.length }} 个席位</span>
      <span v-else-if="extra">按注单玩家视角展示</span>
      <span v-else>{{ reason || '缺少桌面记录' }}，仅展示本人结算
        <button v-if="retry" type="button" @click="load">重试</button>
      </span>
    </div>
    <div class="scroll">
      <table v-if="!view.hundred" class="players">
        <thead><tr><th>玩家</th><th>手牌与牌型</th><th>有效下注</th><th>盈亏</th></tr></thead>
        <tbody>
          <tr v-for="(p, i) in view.seats" :key="i" :class="{ mine: p.own }">
            <td>
              <div class="name">{{ p.name }} <em v-if="p.own">注单玩家</em><em v-else-if="p.bot" class="bot">机器人</em></div>
              <small>{{ p.role }}{{ p.role && p.uid ? " · " : "" }}{{ p.uid || "" }}</small>
            </td>
            <td>
              <span v-if="!p.hands.length" class="muted">未记录手牌</span>
              <div v-for="(hand, j) in p.hands" :key="j" class="hand">
                <small v-if="hand[0]">{{ hand[0] }}</small>
                <card-strip :cards="hand[1]" :type="view.type" />
              </div>
              <div v-if="p.rank || p.folded" class="rank">
                {{ p.rank }} <span v-if="p.folded" class="muted">弃牌</span>
              </div>
              <div v-if="p.premium || p.profit" class="insurance">
                投保 {{ money(p.premium) }}　保险盈亏 <b :class="tone(p.profit)">{{ signed(p.profit) }}</b>
              </div>
            </td>
            <td>{{ money(p.bet) }}</td><td :class="tone(p.net)"><b>{{ signed(p.net) }}</b></td>
          </tr>
        </tbody>
      </table>
      <table v-else-if="view.bets.length">
        <thead><tr><th>投注区域</th><th>赔率</th><th>下注</th><th>返还</th><th>盈亏</th></tr></thead>
        <tbody>
          <tr v-for="(b, i) in view.bets" :key="i">
            <td>{{ b.label }}</td><td>{{ b.odds == null ? '—' : b.odds }}</td>
            <td>{{ money(b.bet) }}</td><td>{{ money(b.payout) }}</td>
            <td :class="tone(b.net)"><b>{{ signed(b.net) }}</b></td>
          </tr>
        </tbody>
      </table>
      <div v-else class="empty">这笔注单没有记录分区下注金额</div>
    </div>
    <footer v-if="view.adminTable && view.type === 19">
      牌型按已发公共牌展示，弃牌玩家不参与比牌。有效下注含保费，盈亏已计入保险。
    </footer>
    <footer v-else-if="!view.adminTable && [19,25].includes(view.type)">牌背表示未公开的手牌。</footer>
  </div>
</template>

<script>
import { getSettlementReplay } from "@/api/data";
import { face, settlementSnapshot } from "./settlementSnapshot";

const CardStrip = {
  functional: true,
  props: { cards: Array, type: Number },
  render(h, { props }) {
    return h("div", { class: "cards" }, props.cards.map((id, index) => {
      const c = face(id, props.type);
      return h("span", { key: index, class: ["card", c.color, { "face-down": c.hidden, tile: c.tile }],
        attrs: { title: c.text + (c.suit || "") } },
        c.hidden ? [] : [c.text, c.suit && h("i", c.suit)]);
    }));
  },
};

export default {
  name: "SettlementSnapshot",
  components: { CardStrip },
  props: { row: { type: Object, required: true }, snapshot: { type: Object, required: true } },
  data() {
    return { extra: null, loading: false, reason: "", retry: false, generation: 0 };
  },
  computed: {
    view() { return this.extra ? settlementSnapshot(this.row, this.extra) : this.snapshot; },
  },
  watch: { row: { immediate: true, handler: "load" } },
  beforeDestroy() { this.generation++; },
  methods: {
    async load() {
      const current = ++this.generation;
      const row = this.row;
      this.extra = null;
      this.reason = "";
      this.retry = false;
      this.loading = false;
      if (!this.snapshot.lookup) return;
      this.loading = true;
      try {
        const response = await getSettlementReplay(row.hash);
        if (current !== this.generation) return;
        const data = response.data.data || {};
        if (data.scope === "table" && data.hash === row.hash && data.detail &&
            Array.isArray(data.detail.firstGameList) &&
            data.detail.firstGameList.some(p => p && String(p.uid) === String(row.userId))) {
          this.extra = data.detail;
        } else {
          this.reason = data.reason || "未找到桌面记录";
          this.retry = true;
        }
      } catch {
        if (current !== this.generation) return;
        this.reason = "读取桌面记录失败";
        this.retry = true;
      } finally {
        if (current === this.generation) this.loading = false;
      }
    },
    money(value) { return value == null ? "—" : value.toFixed(2); },
    signed(value) { return (value > 0 ? "+" : "") + this.money(value); },
    tone(value) { return value > 0 ? "plus" : value < 0 ? "minus" : ""; },
  },
};
</script>

<style scoped>
.snapshot { color:#202f46; font-size:14px; font-variant-numeric:tabular-nums; }
header,.caption,.game,.meta,.summary,.board,.hand { display:flex; align-items:center; gap:10px; flex-wrap:wrap; }
header,.caption { justify-content:space-between; }
header { padding:0 2px 16px; }
.heading { min-width:0; }
.game strong { font-size:21px; letter-spacing:.03em; }
.game span,em { background:#e8f0ff; color:#315db8; border-radius:5px; padding:3px 7px; font-size:12px; font-style:normal; }
.meta,.identity span,small,.muted,.caption span,footer,.insurance { color:#64748b; font-size:12px; }
.meta { margin-top:8px; gap:5px 16px; overflow-wrap:anywhere; }
.identity { display:grid; gap:5px; text-align:right; overflow-wrap:anywhere; }
.amounts { display:grid; grid-template-columns:repeat(3,1fr); padding:18px 0; background:#f5f8fc; border:1px solid #e1e9f2; border-radius:12px; }
.amounts div { display:grid; gap:6px; padding:0 20px; min-width:0; overflow-wrap:anywhere; }
.amounts div+div { border-left:1px solid #dce5ef; }
.amounts strong { font-size:21px; }
.plus { color:#087e5a; }
.minus { color:#c53242; }
.desk { margin-top:14px; padding:16px; border-radius:12px; background:linear-gradient(120deg,#142d45,#1d4351); color:#d3e3eb; }
.summary,.board { gap:16px 28px; justify-content:center; }
.summary { font-size:13px; }
.summary b,.side strong { color:#ffdc96; margin-left:6px; }
.summary+.board { margin-top:14px; padding-top:14px; border-top:1px solid #ffffff26; }
.side { display:grid; justify-items:center; font-size:13px; gap:8px; }
.caption { margin:22px 0 12px; }
.caption strong { font-size:16px; }
button { color:#265ec3; background:none; border:0; cursor:pointer; }
.scroll { border:1px solid #e2e8f0; border-radius:10px; overflow:auto; }
table { border-collapse:collapse; width:100%; min-width:570px; }
th,td { padding:13px 16px; text-align:right; white-space:nowrap; }
th { font-size:12px; color:#64748b; background:#f7f9fc; }
td { border-top:1px solid #e7edf4; }
th:first-child,td:first-child,.players th:nth-last-child(3),.players td:nth-last-child(3) { text-align:left; }
.mine { background:#f3f8ff; }
.bot { background:#eef1f5; color:#53637a; }
.name { max-width:180px; white-space:normal; overflow-wrap:anywhere; margin-bottom:6px; font-weight:600; }
.hand { gap:6px; }
.hand+.hand,.insurance,.rank { margin-top:6px; }
.rank { font-size:12px; color:#385779; }
.snapshot ::v-deep .cards { display:flex; gap:4px; flex-wrap:wrap; }
.snapshot ::v-deep .card { display:inline-flex; align-items:center; justify-content:center; flex-direction:column; width:32px; height:44px; border:1px solid #ccd6e3; border-radius:5px; background:#fff; box-shadow:0 2px 3px #0f172a10; font:bold 16px/1 Arial; color:#142033; }
.snapshot ::v-deep .side .card { width:39px; height:53px; font-size:19px; }
.snapshot ::v-deep .card i { font-size:1.12em; font-style:normal; }
.snapshot ::v-deep .card.tile { width:24px; height:37px; box-shadow:0 3px #8cc6bc; writing-mode:vertical-rl; font-size:14px; }
.snapshot ::v-deep .card.red { color:#c82840; }
.snapshot ::v-deep .card.green { color:#008369; }
.snapshot ::v-deep .card.blue { color:#2563ba; }
.snapshot ::v-deep .card.face-down { background:repeating-linear-gradient(45deg,#48619a 0 3px,#647fb6 3px 5px); box-shadow:inset 0 0 0 3px white; }
footer,.empty { margin:12px; text-align:center; }
@media(max-width:640px){.amounts div{padding:0 8px}.amounts strong{font-size:16px}.identity{text-align:left}}
</style>
