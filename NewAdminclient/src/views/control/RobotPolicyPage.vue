<template>
  <div class="page-shell">
    <el-card shadow="never" class="content-card">
      <div class="panel-head">
        <div>
          <div class="panel-title">机器人开关</div>
          <div class="panel-note">代理单独设置优先。未单独设置的代理使用全站默认。</div>
        </div>
        <el-button :loading="loading || loadingAgents" :disabled="saving" @click="refresh">刷新</el-button>
      </div>
    </el-card>

    <el-card v-loading="loading" shadow="never" class="content-card">
      <div class="panel-head">
        <div>
          <div class="panel-title">全站默认</div>
        </div>
      </div>

      <div class="policy-grid">
        <div class="policy-item">
          <label>默认机器人模式</label>
          <div class="policy-switch-row">
            <el-switch
              v-model="modeOn"
              active-text="有机器人"
              inactive-text="无机器人"
              :disabled="saving || loading || !policy"
              @change="handleModeChange"
            />
          </div>
        </div>
        <div v-if="policy" class="policy-item">
          <label>最近更新</label>
          <div>{{ policy.updatedAt ? formatDateTime(policy.updatedAt) : "—" }}</div>
        </div>
        <div v-if="policy" class="policy-item">
          <label>操作人</label>
          <div>{{ policy.updatedBy || "—" }}</div>
        </div>
        <div v-if="policy" class="policy-item">
          <label>策略版本</label>
          <div>{{ policy.version }}</div>
        </div>
      </div>
    </el-card>

    <el-card shadow="never" class="content-card">
      <div class="panel-head">
        <div>
          <div class="panel-title">按代理设置</div>
          <div class="panel-note">关闭后，普通桌已开始的牌局正常结算，百人桌已接受的机器人下注正常结算。</div>
        </div>
      </div>
      <div class="toolbar-row">
        <el-input
          v-model.trim="search"
          class="agent-search"
          placeholder="代理名称或 ID"
          clearable
          :disabled="loadingAgents || saving"
          @keyup.enter.native="searchAgents"
          @clear="searchAgents"
        />
        <el-button :disabled="loadingAgents || saving" @click="searchAgents">搜索</el-button>
      </div>
      <el-table v-loading="loadingAgents" :data="agents" empty-text="暂无代理">
        <el-table-column prop="id" label="代理 ID" width="140" />
        <el-table-column prop="nickName" label="代理名称" min-width="160" />
        <el-table-column label="机器人设置" min-width="180">
          <template slot-scope="{ row }">
            <el-select
              v-model="row.mode"
              size="small"
              :disabled="loading || loadingAgents || saving || !policy"
              @change="savePolicy($event, row)"
            >
              <el-option label="跟随全站默认" value="inherit" />
              <el-option label="开启" value="on" />
              <el-option label="关闭" value="off" />
            </el-select>
          </template>
        </el-table-column>
        <el-table-column label="配置结果" min-width="120">
          <template slot-scope="{ row }">
            <span v-if="!policy">—</span>
            <el-tag v-else :type="effectiveMode(row.id) === 'on' ? 'success' : 'info'" size="small">
              {{ effectiveMode(row.id) === "on" ? "开启" : "关闭" }}
            </el-tag>
          </template>
        </el-table-column>
      </el-table>
      <div class="pager-wrap">
        <el-pagination
          background
          layout="total, prev, pager, next"
          :current-page="page"
          :page-size="pageSize"
          :total="total"
          :disabled="loadingAgents || saving"
          @current-change="fetchAgents"
        />
      </div>
    </el-card>
  </div>
</template>

<script>
import { getRobotPolicy, getRobotPolicyAgents, updateRobotPolicy } from "@/api/data";
import { formatDateTime } from "./controlHelpers";

export default {
  name: "RobotPolicyPage",
  data() {
    return {
      loading: false,
      loadingAgents: false,
      saving: false,
      modeOn: false,
      policy: null,
      agents: [],
      search: "",
      appliedSearch: "",
      page: 1,
      pageSize: 20,
      total: 0,
    };
  },
  methods: {
    formatDateTime,
    agentMode(id) {
      return this.policy?.agents?.[id] || "inherit";
    },
    effectiveMode(id) {
      const mode = this.agentMode(id);
      return mode === "inherit" ? this.policy.mode : mode;
    },
    applyPolicy(payload) {
      this.policy = payload;
      this.modeOn = this.policy.mode === "on";
      this.agents.forEach((agent) => {
        agent.mode = this.agentMode(agent.id);
      });
    },
    refresh() {
      if (this.saving || this.loading || this.loadingAgents) return;
      this.fetchPolicy();
      this.fetchAgents(this.page);
    },
    async fetchPolicy() {
      this.loading = true;
      try {
        const response = await getRobotPolicy();
        this.applyPolicy(response.data.data);
      } catch (error) {
        this.$message.error("读取机器人策略失败");
      } finally {
        this.loading = false;
      }
    },
    searchAgents() {
      if (this.loadingAgents || this.saving) return;
      this.appliedSearch = this.search;
      this.fetchAgents(1);
    },
    async fetchAgents(page) {
      if (this.loadingAgents || this.saving) return;
      this.loadingAgents = true;
      try {
        const response = await getRobotPolicyAgents({ page, search: this.appliedSearch });
        const { agents, total, pageSize } = response.data.data;
        this.agents = agents.map((agent) => ({ ...agent, mode: this.agentMode(agent.id) }));
        this.page = page;
        this.total = total;
        this.pageSize = pageSize;
      } catch (error) {
        this.$message.error("读取代理列表失败");
      } finally {
        this.loadingAgents = false;
      }
    },
    handleModeChange(value) {
      this.savePolicy(value ? "on" : "off");
    },
    async savePolicy(mode, agent) {
      this.saving = true;
      try {
        const response = await updateRobotPolicy(agent ? { mode, agentId: agent.id } : { mode });
        this.applyPolicy(response.data.data);
        this.$message.success(agent ? "代理机器人设置已保存" : "全站默认设置已保存");
      } catch (error) {
        if (agent) agent.mode = this.agentMode(agent.id);
        else this.modeOn = this.policy.mode === "on";
        this.$message.error("保存机器人策略失败");
      } finally {
        this.saving = false;
      }
    },
  },
  mounted() {
    this.refresh();
  },
};
</script>

<style scoped>
.policy-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));
  gap: 16px;
}

.policy-item label {
  display: block;
  margin-bottom: 8px;
  color: #909399;
  font-size: 13px;
}

.agent-search {
  width: 240px;
}

.policy-switch-row {
  min-height: 32px;
  display: flex;
  align-items: center;
}
</style>
