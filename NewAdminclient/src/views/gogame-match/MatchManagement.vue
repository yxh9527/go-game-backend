<template>
  <div class="gogame-match">
    <header class="match-page-header">
      <div><h1>比赛管理</h1><p>比赛配置、盲注结构、奖励和排期</p></div>
      <site-agent-picker @change="selectAgent" />
    </header>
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
        createTextNode: (text) => document.createTextNode(text),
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

<style src="./management.css"></style>
