const readers = new WeakMap();

export function resetVisualConfig(textarea) {
  readers.delete(textarea);
}

export function readVisualConfig(textarea) {
  const read = readers.get(textarea);
  if (read) read();
  return JSON.parse(textarea.value);
}

function element(document, tag, text, className) {
  const node = document.createElement(tag);
  if (text != null) node.textContent = text;
  if (className) node.className = className;
  return node;
}

function action(document, parent, label, work) {
  const button = element(document, "button", label);
  button.type = "button";
  button.onclick = work;
  parent.append(button);
  return button;
}

function control(document, parent, label, value, type, update, options = []) {
  const wrap = element(document, "label", label);
  const input = element(document, options.length ? "select" : "input");
  input.setAttribute("aria-label", label);
  if (options.length) {
    for (const [id, name] of options) {
      const option = element(document, "option", name);
      option.value = id;
      input.append(option);
    }
  } else {
    input.type = type;
    if (type === "number") {
      input.min = "0";
      input.step = "1";
    }
  }
  input.value = value == null ? "" : value;
  input.oninput = input.onchange = () =>
    update(type === "number" ? Number(input.value) : input.value);
  wrap.append(input);
  parent.append(wrap);
  return input;
}

function integer(value, label, minimum = 0) {
  if (!Number.isSafeInteger(Number(value)) || Number(value) < minimum)
    throw Error(label + "须为不小于 " + minimum + " 的整数");
}

export function mountBlindEditor(document, textarea) {
  const levels = JSON.parse(textarea.value || "[]");
  if (!Array.isArray(levels))
    throw Error("盲注模板格式无效，请检查已保存的模板");
  const previous = textarea.parentElement.querySelector(".blind-level-editor");
  if (previous) previous.remove();
  const root = element(document, "div", null, "blind-level-editor");
  textarea.before(root);
  textarea.hidden = true;
  function validate() {
    if (!levels.length || levels.length > 512)
      throw Error("盲注模板需要 1 至 512 行级别");
    if (
      Number(levels[0].type) !== 1 ||
      Number(levels[levels.length - 1].type) !== 1
    )
      throw Error("盲注结构须以正常级别开始和结束");
    levels.forEach((row, index) => {
      const label = "第 " + (index + 1) + " 行";
      integer(row.level, label + "级别", 1);
      for (const key of ["min", "max", "bet", "interval"])
        integer(row[key], label);
      if (row.type === 1 && (row.min <= 0 || row.max < row.min))
        throw Error(label + "大盲须不小于小盲，小盲须大于 0");
      if (row.type !== 2 && index < levels.length - 1 && row.interval <= 0)
        throw Error(
          label + "持续时间须大于 0，末级可以设为 0 表示持续至比赛结束",
        );
      if (row.type === 3 && row.interval <= 0)
        throw Error(label + "休息时间须大于 0");
      if (row.type === 2 && levels[index + 1]?.type !== 1)
        throw Error(label + "暂停点后须接正常级别");
    });
  }
  function sync() {
    textarea.value = JSON.stringify(levels);
  }
  function render() {
    root.replaceChildren();
    const toolbar = element(document, "div", null, "config-toolbar");
    toolbar.append(
      element(document, "h3", "盲注结构 · " + levels.length + " 行"),
    );
    action(document, toolbar, "添加正常级别", () => {
      const last = levels[levels.length - 1];
      if (last && last.interval === 0) last.interval = 300;
      levels.push({
        level: Math.max(0, ...levels.map((row) => Number(row.level) || 0)) + 1,
        min: last?.min || 10,
        max: last?.max || 20,
        bet: last?.bet || 0,
        interval: 0,
        type: 1,
      });
      sync();
      render();
    });
    root.append(toolbar);
    levels.forEach((row, index) => {
      row.type = Number(row.type ?? 1);
      for (const key of ["min", "max", "bet", "interval"])
        row[key] = Number(row[key] ?? 0);
      row.level = Number(row.level ?? index + 1);
      const line = element(document, "div", null, "config-level-row");
      line.append(
        element(document, "span", String(index + 1), "config-row-number"),
      );
      control(document, line, "级别", row.level, "number", (v) => {
        row.level = v;
        sync();
      });
      control(
        document,
        line,
        "类型",
        row.type,
        "number",
        (v) => {
          row.type = v;
          if (v === 2) row.interval = 0;
          if (v === 3 && !row.interval) row.interval = 300;
          sync();
          render();
        },
        [
          [1, "正常级别"],
          [2, "等待人工恢复"],
          [3, "定时休息"],
        ],
      );
      for (const [key, label] of [
        ["min", "小盲"],
        ["max", "大盲"],
        ["bet", "底注"],
        ["interval", "持续秒数"],
      ]) {
        const input = control(
          document,
          line,
          label,
          row[key],
          "number",
          (v) => {
            row[key] = v;
            sync();
          },
        );
        input.disabled = key === "interval" ? row.type === 2 : row.type !== 1;
      }
      const actions = element(document, "div", null, "config-row-actions");
      action(document, actions, "上移", () => {
        [levels[index - 1], levels[index]] = [row, levels[index - 1]];
        sync();
        render();
      }).disabled = index === 0;
      action(document, actions, "下移", () => {
        [levels[index], levels[index + 1]] = [levels[index + 1], row];
        sync();
        render();
      }).disabled = index === levels.length - 1;
      action(document, actions, "删除", () => {
        levels.splice(index, 1);
        sync();
        render();
      });
      line.append(actions);
      root.append(line);
    });
    root.append(
      element(
        document,
        "p",
        "持续时间单位为秒。末级设为 0 时持续至比赛结束；人工暂停点由管理员恢复。",
        "config-help",
      ),
    );
  }
  readers.set(textarea, () => {
    validate();
    sync();
  });
  render();
}

export function mountAwardEditor(document, container, textarea, tickets = []) {
  const config = JSON.parse(textarea.value);
  const ranks =
    typeof config.detail === "string"
      ? JSON.parse(config.detail || "[]")
      : config.detail || [];
  if (!Array.isArray(ranks)) throw Error("奖励模板明细格式无效");
  config.detail = ranks;
  const root = element(document, "div", null, "award-rank-editor");
  container.append(root);
  function sync() {
    // Other form fields remain owned by the normal field merger.
    const current = JSON.parse(textarea.value);
    current.detail = ranks;
    textarea.value = JSON.stringify(current);
  }
  function validate() {
    const seen = new Set();
    for (const rank of ranks) {
      integer(rank.rank, "奖励名次", 1);
      if (seen.has(Number(rank.rank))) throw Error("奖励名次不能重复");
      seen.add(Number(rank.rank));
      for (const item of rank.items) {
        integer(item.amount, "奖励数量", 1);
        if (item.kind === "ticket") {
          integer(item.ticketId, "门票种类", 1);
          if (item.amount > 1000) throw Error("单项门票奖励最多 1000 张");
        } else if (item.kind === "money") {
          if (!/^[A-Z0-9]{1,12}$/.test(item.currency || ""))
            throw Error("请输入有效的奖励币种");
        } else throw Error("请选择有效的奖励类型");
      }
    }
  }
  function render() {
    root.replaceChildren();
    const toolbar = element(document, "div", null, "config-toolbar");
    toolbar.append(
      element(document, "h3", "获奖名次 · " + ranks.length + " 个"),
    );
    action(document, toolbar, "添加获奖名次", () => {
      ranks.push({
        rank: Math.max(0, ...ranks.map((row) => Number(row.rank) || 0)) + 1,
        items: [],
      });
      sync();
      render();
    });
    root.append(toolbar);
    for (const rank of ranks) {
      if (!Array.isArray(rank.items)) throw Error("奖励项目格式无效");
      const card = element(document, "div", null, "award-rank-card");
      const head = element(document, "div", null, "config-toolbar");
      control(document, head, "获奖名次", rank.rank, "number", (v) => {
        rank.rank = v;
        sync();
      });
      action(document, head, "添加奖金", () => {
        rank.items.push({ kind: "money", currency: "CNY", amount: 1 });
        sync();
        render();
      });
      action(document, head, "添加门票", () => {
        rank.items.push({ kind: "ticket", ticketId: 0, amount: 1 });
        sync();
        render();
      });
      action(document, head, "删除名次", () => {
        ranks.splice(ranks.indexOf(rank), 1);
        sync();
        render();
      });
      card.append(head);
      for (const item of rank.items) {
        const line = element(document, "div", null, "award-item-row");
        line.append(
          element(
            document,
            "strong",
            item.kind === "ticket" ? "门票奖励" : "奖金奖励",
          ),
        );
        if (item.kind === "ticket") {
          const options = [
            [0, "请选择门票"],
            ...tickets
              .filter(
                (row) =>
                  !row.disabled || Number(row.id) === Number(item.ticketId),
              )
              .map((row) => [row.id, row.name]),
          ];
          if (
            item.ticketId &&
            !options.some(([id]) => Number(id) === Number(item.ticketId))
          )
            options.push([item.ticketId, "门票 #" + item.ticketId]);
          control(
            document,
            line,
            "门票种类",
            item.ticketId,
            "number",
            (v) => {
              item.ticketId = v;
              sync();
            },
            options,
          );
        } else
          control(document, line, "币种", item.currency, "text", (v) => {
            item.currency = v;
            sync();
          });
        control(
          document,
          line,
          item.kind === "ticket" ? "张数" : "金额（最小积分）",
          item.amount,
          "number",
          (v) => {
            item.amount = v;
            sync();
          },
        );
        action(document, line, "移除奖励", () => {
          rank.items.splice(rank.items.indexOf(item), 1);
          sync();
          render();
        });
        card.append(line);
      }
      if (!rank.items.length)
        card.append(
          element(
            document,
            "p",
            "为该名次添加奖金或门票，可同时配置多项奖励。",
            "config-help",
          ),
        );
      root.append(card);
    }
    if (!ranks.length)
      root.append(
        element(
          document,
          "p",
          "点击“添加获奖名次”开始配置奖励。",
          "config-help",
        ),
      );
  }
  readers.set(textarea, () => {
    validate();
    sync();
  });
  render();
}
