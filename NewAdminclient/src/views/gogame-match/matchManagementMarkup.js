import { managementMarkup } from "./managementForms";

export default `
<section class="workspace-toolbar">
  <nav aria-label="比赛管理模块"><button id="matchesTab" class="is-active">比赛总览</button><button id="blindsTab">盲注模板</button><button id="operationsTab">排期、门票与奖励</button></nav>
  <div><span id="notice" role="status" aria-live="polite"></span><button id="refresh">刷新数据</button></div>
</section>
<section id="matches">
  <div id="matchSummary" class="match-summary"></div>
  <div class="filter-bar">
    <label>搜索比赛<input id="matchSearch" type="search" placeholder="比赛名称或 ID"></label>
    <label>比赛状态<select id="stateFilter"><option value="">全部状态</option><option value="0">草稿</option><option value="1">报名中</option><option value="late">延迟报名中</option><option value="2">进行中</option><option value="paused">暂停／等待暂停</option><option value="3">已结束</option><option value="4">已取消／作废</option></select></label>
    <label><input type="checkbox" id="showArchived">包含已归档</label><label><input type="checkbox" id="pendingOnly">只看资金待处理</label><button id="newMatch" class="primary">新建比赛</button>
  </div>
  <div class="scroll"><table><thead><tr><th>ID</th><th>比赛与报名条件</th><th>状态</th><th>延迟报名</th><th>开赛与盲注</th><th>参赛人数</th><th>资金处理</th><th>操作</th></tr></thead><tbody id="matchRows"></tbody></table></div>
  <p class="config-help">比赛自动开赛与结束。人工暂停等待当前手牌和结算动画完成，暂停期间冻结盲注、延迟报名及复活窗口。终止比赛将作废并全退。</p>
  <form id="matchEditor" class="hide"><h2 id="matchTitle">比赛配置</h2><div id="publicationFields"><label>创建范围<select id="publicationScope"><option value="agent">当前选择的代理</option><option value="all">所有代理（创建并开放报名）</option></select></label><p class="config-help">所有代理发布会给当前已存在的每个代理创建独立比赛。新代理可另行发布；各场报名、筹码和奖励独立结算。</p></div><div id="publicationResult" role="status" aria-live="polite"></div><div id="matchFields" class="match-fields"></div><textarea id="matchData" hidden></textarea><div class="editor-actions"><button type="submit" class="primary">保存比赛</button><button type="button" id="closeMatch">关闭</button></div></form>
  <div id="financeDetails"></div><div id="runtimeDetails" class="hide"></div>
</section>
<section id="blinds" class="hide">
  <div class="config-toolbar"><div><h2>盲注模板</h2><p class="config-help">配置每级盲注、底注和持续时间，可插入人工暂停点及定时休息。</p></div><button id="newBlind" class="primary">新建盲注模板</button></div>
  <div class="scroll"><table><thead><tr><th>ID</th><th>名称</th><th>级别数</th><th>操作</th></tr></thead><tbody id="blindRows"></tbody></table></div>
  <form id="blindEditor" class="hide"><h2>编辑盲注结构</h2><label>模板名称<input id="blindName" required maxlength="128" placeholder="例如：标准快速赛"></label><textarea id="blindData" hidden></textarea><div class="editor-actions"><button type="submit" class="primary">保存盲注模板</button><button type="button" id="closeBlind">关闭</button></div></form>
</section>
${managementMarkup}
`;
