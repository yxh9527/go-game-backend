<template>
  <div class="page-shell">
    <el-card shadow="never" class="content-card">
      <div class="panel-head">
        <div>
          <div class="panel-kicker">Control</div>
          <div class="panel-title">池控灰度</div>
          <div class="panel-note">
            默认全站强制（enforce）。代理设为影子（shadow）时仍选型，但候选全可赔，reason 含 /SHADOW。
          </div>
        </div>
        <div class="panel-actions">
          <el-button :loading="loading" @click="fetchPolicy">刷新</el-button>
          <el-button type="primary" :loading="saving" @click="handleSave">保存</el-button>
        </div>
      </div>
    </el-card>

    <el-card v-loading="loading" shadow="never" class="content-card">
      <div class="panel-head">
        <div>
          <div class="panel-kicker">Policy</div>
          <div class="panel-title">当前策略</div>
        </div>
      </div>

      <div class="policy-grid">
        <div class="policy-item">
          <label>默认模式</label>
          <el-radio-group v-model="defaultMode" :disabled="saving">
            <el-radio-button label="enforce">强制</el-radio-button>
            <el-radio-button label="shadow">影子</el-radio-button>
          </el-radio-group>
        </div>
        <div class="policy-item">
          <label>defaultMode</label>
          <div class="policy-value">{{ policy.defaultMode || "-" }}</div>
        </div>
        <div class="policy-item">
          <label>version</label>
          <div class="policy-value">{{ policy.version || 0 }}</div>
        </div>
        <div class="policy-item">
          <label>updatedAt</label>
          <div class="policy-value">{{ formatUpdatedAt(policy.updatedAt) }}</div>
        </div>
        <div class="policy-item">
          <label>updatedBy</label>
          <div class="policy-value">{{ policy.updatedBy || "-" }}</div>
        </div>
      </div>
    </el-card>

    <el-card v-loading="loading" shadow="never" class="content-card">
      <div class="panel-head">
        <div>
          <div class="panel-kicker">Agents</div>
          <div class="panel-title">按代理覆盖</div>
          <div class="panel-note">仅列出的代理使用覆盖模式；未列出的走默认模式。</div>
        </div>
        <el-button size="small" :disabled="saving" @click="addAgentRow">添加代理</el-button>
      </div>

      <el-table :data="agentRows" border stripe empty-text="暂无代理覆盖">
        <el-table-column label="代理 ID" min-width="160">
          <template slot-scope="scope">
            <el-input
              v-model="scope.row.agentId"
              placeholder="例如 7"
              :disabled="saving"
              clearable
            />
          </template>
        </el-table-column>
        <el-table-column label="模式" min-width="180">
          <template slot-scope="scope">
            <el-select v-model="scope.row.mode" :disabled="saving" placeholder="选择模式">
              <el-option label="强制 (enforce)" value="enforce" />
              <el-option label="影子 (shadow)" value="shadow" />
            </el-select>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="100" align="center">
          <template slot-scope="scope">
            <el-button
              type="text"
              style="color: #f56c6c"
              :disabled="saving"
              @click="removeAgentRow(scope.$index)"
            >
              删除
            </el-button>
          </template>
        </el-table-column>
      </el-table>
    </el-card>
  </div>
</template>

<script>
import { getPoolControlPolicy, updatePoolControlPolicy } from "@/api/data";
import { formatDateTime } from "./controlHelpers";

export default {
  name: "PoolControlPolicyPage",
  data() {
    return {
      loading: false,
      saving: false,
      defaultMode: "enforce",
      agentRows: [],
      policy: {
        defaultMode: "enforce",
        agents: {},
        version: 0,
        updatedAt: 0,
        updatedBy: "",
      },
    };
  },
  methods: {
    formatUpdatedAt(value) {
      if (!value) return "-";
      return formatDateTime(value) || "-";
    },
    agentsToRows(agents) {
      const map = agents || {};
      return Object.keys(map)
        .sort((a, b) => Number(a) - Number(b) || String(a).localeCompare(String(b)))
        .map((agentId) => ({
          agentId: String(agentId),
          mode: map[agentId] === "shadow" ? "shadow" : "enforce",
        }));
    },
    rowsToAgents(rows) {
      const agents = {};
      (rows || []).forEach((row) => {
        const agentId = String(row.agentId || "").trim();
        if (!agentId) return;
        agents[agentId] = row.mode === "shadow" ? "shadow" : "enforce";
      });
      return agents;
    },
    applyPolicy(payload) {
      const next = payload || {};
      const defaultMode = next.defaultMode === "shadow" ? "shadow" : "enforce";
      this.policy = {
        defaultMode,
        agents: next.agents || {},
        version: next.version || 0,
        updatedAt: next.updatedAt || 0,
        updatedBy: next.updatedBy || "",
      };
      this.defaultMode = defaultMode;
      this.agentRows = this.agentsToRows(this.policy.agents);
    },
    addAgentRow() {
      this.agentRows.push({ agentId: "", mode: "shadow" });
    },
    removeAgentRow(index) {
      this.agentRows.splice(index, 1);
    },
    validateBeforeSave() {
      const seen = {};
      for (let i = 0; i < this.agentRows.length; i += 1) {
        const agentId = String(this.agentRows[i].agentId || "").trim();
        if (!agentId) {
          this.$message.warning(`第 ${i + 1} 行代理 ID 不能为空`);
          return false;
        }
        if (seen[agentId]) {
          this.$message.warning(`代理 ID ${agentId} 重复`);
          return false;
        }
        seen[agentId] = true;
        if (this.agentRows[i].mode !== "enforce" && this.agentRows[i].mode !== "shadow") {
          this.$message.warning(`代理 ${agentId} 模式无效`);
          return false;
        }
      }
      if (this.defaultMode !== "enforce" && this.defaultMode !== "shadow") {
        this.$message.warning("默认模式无效");
        return false;
      }
      return true;
    },
    async fetchPolicy() {
      this.loading = true;
      try {
        const response = await getPoolControlPolicy();
        this.applyPolicy(response.data.data || {});
      } catch (error) {
        this.$message.error("读取池控灰度策略失败");
      } finally {
        this.loading = false;
      }
    },
    async handleSave() {
      if (!this.validateBeforeSave()) return;
      this.saving = true;
      try {
        const response = await updatePoolControlPolicy({
          defaultMode: this.defaultMode,
          agents: this.rowsToAgents(this.agentRows),
        });
        this.applyPolicy(response.data.data || {});
        this.$message.success("池控灰度策略已保存");
      } catch (error) {
        this.$message.error("保存池控灰度策略失败");
      } finally {
        this.saving = false;
      }
    },
  },
  mounted() {
    this.fetchPolicy();
  },
};
</script>

<style scoped>
.panel-actions {
  display: flex;
  align-items: center;
  gap: 8px;
}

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

.policy-value {
  min-height: 32px;
  line-height: 32px;
  color: #303133;
  font-size: 14px;
  word-break: break-all;
}
</style>
