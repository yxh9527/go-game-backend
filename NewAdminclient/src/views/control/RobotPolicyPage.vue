<template>
  <div class="page-shell">
    <el-card shadow="never" class="content-card">
      <div class="panel-head">
        <div>
          <div class="panel-kicker">Control</div>
          <div class="panel-title">机器人开关</div>
          <div class="panel-note">全站总闸：有机器人 / 无机器人。切换后下局生效。</div>
        </div>
        <el-button :loading="loading" @click="fetchPolicy">刷新</el-button>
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
          <label>机器人模式</label>
          <div class="policy-switch-row">
            <el-switch
              v-model="modeOn"
              active-text="有机器人"
              inactive-text="无机器人"
              :disabled="saving"
              @change="handleModeChange"
            />
          </div>
        </div>
        <div class="policy-item">
          <label>mode</label>
          <div class="policy-value">{{ policy.mode || "-" }}</div>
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
  </div>
</template>

<script>
import { getRobotPolicy, updateRobotPolicy } from "@/api/data";
import { formatDateTime } from "./controlHelpers";

export default {
  name: "RobotPolicyPage",
  data() {
    return {
      loading: false,
      saving: false,
      modeOn: false,
      policy: {
        mode: "off",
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
    applyPolicy(payload) {
      const next = payload || {};
      this.policy = {
        mode: next.mode || "off",
        version: next.version || 0,
        updatedAt: next.updatedAt || 0,
        updatedBy: next.updatedBy || "",
      };
      this.modeOn = this.policy.mode === "on";
    },
    async fetchPolicy() {
      this.loading = true;
      try {
        const response = await getRobotPolicy();
        this.applyPolicy(response.data.data || {});
      } catch (error) {
        this.$message.error("读取机器人策略失败");
      } finally {
        this.loading = false;
      }
    },
    async handleModeChange(value) {
      const mode = value ? "on" : "off";
      this.saving = true;
      try {
        const response = await updateRobotPolicy({ mode });
        this.applyPolicy(response.data.data || {});
        this.$message.success(mode === "on" ? "已开启机器人" : "已关闭机器人");
      } catch (error) {
        this.modeOn = this.policy.mode === "on";
        this.$message.error("保存机器人策略失败");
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

.policy-switch-row {
  min-height: 32px;
  display: flex;
  align-items: center;
}
</style>
