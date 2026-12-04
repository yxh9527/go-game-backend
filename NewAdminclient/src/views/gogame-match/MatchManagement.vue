<template>
  <div class="gogame-match">
    <h1>比赛管理</h1>
    <site-agent-picker @change="selectAgent" />
    <div ref="management" v-html="markup"></div>
  </div>
</template>

<script>
import SiteAgentPicker from "@/components/SiteAgentPicker.vue";
import { getToken } from "@/libs/util";
import markup from "./matchManagementMarkup";
import * as forms from "./managementForms";
import { createAdminRequests } from "./managementRequests";
import { createAdminSubmissions } from "./managementSubmissions";
import { createAdminRefresh } from "./managementRefresh";

const apiBase = "/api/auth/v1/gogame-match";

export default {
  name: "GogameMatchManagement",
  components: { SiteAgentPicker },
  data: () => ({ markup, agentId: null }),
  mounted() {
    const root = this.$refs.management;
    const disposers = [];
    const page = forms.startAdminPage({
      document: {
        getElementById: (id) => root.querySelector("#" + id),
        createElement: (tag) => document.createElement(tag),
        get hidden() { return document.hidden; },
      },
      identity: () => ({ token: getToken() || "", agent: this.agentId ? String(this.agentId) : "" }),
      apiBase,
      fetch: (url, options) => {
        const target = new URL(url, window.location.origin);
        target.searchParams.set("token", getToken() || "");
        return window.fetch(target, options);
      },
      crypto: window.crypto,
      setInterval: window.setInterval.bind(window),
      clearInterval: window.clearInterval.bind(window),
      addEventListener: (_event, dispose) => disposers.push(dispose),
      confirm: window.confirm.bind(window),
      prompt: window.prompt.bind(window),
      factories: { ...forms, createAdminRequests, createAdminSubmissions, createAdminRefresh },
    });
    this.disposeManagement = () => disposers.forEach((dispose) => dispose());
    this.refreshManagement = () => {
      page.adminRequests.sync();
      if (this.agentId) root.querySelector("#refresh").click();
    };
    if (this.agentId) this.refreshManagement();
  },
  beforeDestroy() {
    if (this.disposeManagement) this.disposeManagement();
  },
  methods: {
    selectAgent({ agentId }) {
      this.agentId = agentId;
      if (this.refreshManagement) this.refreshManagement();
    },
  },
};
</script>

<style>
.gogame-match section { background:white;padding:20px;border-radius:12px;margin:18px 0 }
.gogame-match label { display:inline-block;margin:6px 14px 6px 0 }
.gogame-match input, .gogame-match select, .gogame-match button, .gogame-match textarea { font:inherit;border:1px solid #cdd3dd;border-radius:5px;padding:8px }
.gogame-match button { cursor:pointer;background:#fff;margin:3px }
.gogame-match button:hover { background:#edf3ff }
.gogame-match button:disabled { opacity:.5 }
.gogame-match textarea { box-sizing:border-box;width:100%;min-height:200px;font:14px monospace }
.gogame-match table { border-collapse:collapse;width:100%;margin-top:16px }
.gogame-match td, .gogame-match th { padding:10px;text-align:left;border-bottom:1px solid #e8ebf0 }
.gogame-match small { color:#647084 }
.gogame-match #notice { white-space:pre-wrap;min-height:24px }
.gogame-match #notice[data-error="true"] { color:#b42318 }
.gogame-match .scroll { overflow:auto }
.gogame-match .hide { display:none }
</style>
