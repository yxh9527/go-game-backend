function text(document, parent, tag, value, className) {
  const node = document.createElement(tag);
  node.textContent = value == null || value === "" ? "—" : String(value);
  if (className) node.className = className;
  parent.append(node);
  return node;
}

export function renderMetrics(document, parent, values) {
  const grid = document.createElement("div");
  grid.className = "detail-metrics";
  for (const [label, value] of values) {
    const card = document.createElement("div");
    text(document, card, "span", label);
    text(document, card, "strong", value);
    grid.append(card);
  }
  parent.append(grid);
}

function detailTable(document, parent, title, columns, rows) {
  text(document, parent, "h3", title);
  if (!rows.length)
    return void text(document, parent, "p", "暂无记录", "config-help");
  const scroll = document.createElement("div");
  scroll.className = "scroll";
  const table = document.createElement("table");
  const head = document.createElement("tr");
  for (const [label] of columns) text(document, head, "th", label);
  const thead = document.createElement("thead");
  thead.append(head);
  table.append(thead);
  const body = document.createElement("tbody");
  for (const row of rows) {
    const line = document.createElement("tr");
    for (const [, value] of columns) text(document, line, "td", value(row));
    body.append(line);
  }
  table.append(body);
  scroll.append(table);
  parent.append(scroll);
}

const statuses = {
  pending: "扣款待确认",
  registered: "已报名",
  playing: "参赛中",
  eliminated: "已淘汰",
  winner: "获胜",
  refund_pending: "退款待确认",
  refunded: "已退款",
  failed: "失败",
  admitted: "复活成功",
  paid: "已发放",
  cancelled: "已取消",
};
const at = (value) => (value ? new Date(Number(value)).toLocaleString() : "—");

export function renderRuntimeDetails(document, root, info, close) {
  root.replaceChildren();
  root.classList.remove("hide");
  const row = info.row || {},
    state = info.state || {},
    clock = state.clock || {};
  const head = document.createElement("div");
  head.className = "config-toolbar";
  text(
    document,
    head,
    "h2",
    (row.championship_name || "比赛") + " · 运行详情 #" + row.id,
  );
  const button = text(document, head, "button", "关闭详情");
  button.type = "button";
  button.onclick = close;
  root.append(head);
  renderMetrics(document, root, [
    [
      "比赛状态",
      ["草稿", "报名中", "进行中", "已结束", "已取消／作废"][
        Number(row.state)
      ] || "未知",
    ],
    ["开赛时间", at(row.start_time)],
    ["结束时间", at(row.end_time)],
    ["当前盲注级别", clock.currentBlindLv ?? "—"],
    ["当前大盲", clock.bigBlind ?? "—"],
    ["下次升盲时间", at(clock.nextBlindAt)],
    ["休息结束时间", at(clock.restUntil)],
    [
      "暂停状态",
      clock.pauseRequested
        ? clock.pauseAt != null
          ? "已暂停"
          : "等待本局结束"
        : "未暂停",
    ],
    ["游戏服", state.gameServerInstanceId || "—"],
    ["桌数", (state.tables || []).length],
  ]);
  if (
    state.cancelReason ||
    state.termination?.reason ||
    state.invalidated?.reason
  )
    text(
      document,
      root,
      "p",
      "取消／作废原因 · " +
        (state.cancelReason ||
          state.termination?.reason ||
          state.invalidated?.reason),
      "detail-warning",
    );
  const entries = Object.values(state.registrations || {});
  detailTable(
    document,
    root,
    "参赛玩家",
    [
      ["玩家 ID", (e) => e.userId],
      ["名称", (e) => e.name],
      ["状态", (e) => statuses[e.status] || e.status],
      ["当前积分", (e) => e.points],
      ["名次", (e) => e.rank || "—"],
      ["房间", (e) => e.roomId || "—"],
      [
        "报名费／服务费",
        (e) =>
          (e.plan?.gold ?? 0) +
          " / " +
          (e.plan?.service ?? 0) +
          " " +
          (e.plan?.currency || ""),
      ],
      ["最近错误", (e) => e.lastError || "—"],
    ],
    entries,
  );
  const payments = entries.flatMap((e) => [e, ...(e.reentries || [])]);
  detailTable(
    document,
    root,
    "报名与复活资金记录",
    [
      ["玩家 ID", (e) => e.userId],
      ["类型", (e) => (e.reentry ? "复活" : "报名")],
      ["状态", (e) => statuses[e.status] || e.status],
      ["币种", (e) => e.plan?.currency],
      ["报名费", (e) => e.plan?.gold],
      ["服务费", (e) => e.plan?.service],
      ["创建时间", (e) => at(e.createdAt)],
      ["最近错误", (e) => e.lastError || "—"],
    ],
    payments,
  );
  detailTable(
    document,
    root,
    "奖励发放",
    [
      ["玩家 ID", (e) => e.plan?.userId],
      [
        "类型",
        (e) =>
          e.plan?.kind === "ticket" ? "门票 #" + e.plan.ticketId : "奖金",
      ],
      ["金额／张数", (e) => e.plan?.amount],
      ["币种", (e) => e.plan?.currency],
      [
        "状态",
        (e) =>
          ({ pending: "待发放", paid: "已发放", cancelled: "已取消" })[
            e.status
          ] || e.status,
      ],
      ["最近错误", (e) => e.lastError || "—"],
    ],
    state.prizes || [],
  );
  detailTable(
    document,
    root,
    "比赛桌",
    [
      ["房间 ID", (e) => e.room_id ?? e.roomId],
      ["游戏服", (e) => e.gameServerId ?? e.game_server_instance_id],
      ["人数", (e) => e.player_nums ?? e.players?.length ?? "—"],
    ],
    state.tables || [],
  );
  detailTable(
    document,
    root,
    "暂停与恢复记录",
    [
      ["时间", (e) => at(e.at)],
      ["操作", (e) => (e.paused ? "暂停" : "恢复")],
      ["版本", (e) => e.version],
      ["确认版本", (e) => e.ackVersion ?? "—"],
      ["操作代理", (e) => e.actor?.agentId],
    ],
    state.pauseHistory || [],
  );
  root.scrollIntoView({ behavior: "smooth", block: "start" });
}
