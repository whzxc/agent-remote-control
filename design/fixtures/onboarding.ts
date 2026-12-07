export type OnboardingStep = {
  name: string;
  fixture: string;
  title?: string;
  labels?: string[];
  active?: number;
  subtitle?: string;
  done?: boolean;
  back?: string;
  action?: string;
  busy?: boolean;
  body: string;
  locale?: "en" | "zh-CN";
};

export const maskedAddress = "teatnsestonon.ssthssr.oshranr";
export const methods = [
  {
    value: "relay",
    label: "创建我的中继",
    description: "推荐 · 部署到你的 Cloudflare 免费账号",
  },
  { value: "join", label: "粘贴中继链接", description: "粘贴中继邀请链接" },
  {
    value: "own",
    label: "使用自有地址",
    description: "已有域名、隧道或反向代理",
  },
];
const sourceLabels = ["平台 · Claude", "连接 · My relay", "配置", "批准"];
const connectionLabels = ["方式 · 创建我的中继", "配置", "就绪"];
export const onboardingFrames: OnboardingStep[] = [
  {
    name: "connection-antigravity-revoked",
    fixture: "p3-connection-antigravity-revoked@light",
    title: "Add connection",
    labels: ["Method · Antigravity", "Configure", "Ready"],
    active: 1,
    back: "Back",
    action: "Continue",
    body: "antigravity-revoked",
    locale: "en",
  },
  { name: "welcome", fixture: "p3-welcome@light", body: "welcome" },
  {
    name: "source-product",
    fixture: "p3-source-fixed@light",
    title: "添加控制源",
    subtitle: "经由 My relay",
    labels: ["平台", "连接", "配置", "批准"],
    active: 0,
    action: "继续",
    body: "products",
  },
  {
    name: "source-connection",
    fixture: "p3-source-connection@light",
    title: "添加 Claude",
    labels: ["平台 · Claude", "连接", "配置", "批准"],
    active: 1,
    back: "返回",
    action: "继续",
    body: "connection",
  },
  {
    name: "source-empty",
    fixture: "p3-source-empty@light",
    title: "添加 Claude",
    labels: ["平台 · Claude", "连接", "配置", "批准"],
    active: 1,
    back: "返回",
    body: "empty",
  },
  {
    name: "source-local",
    fixture: "p3-source-local@light",
    title: "添加 Claude Code",
    labels: ["平台 · Claude Code", "连接 · Claude Code", "配置", "批准"],
    active: 2,
    back: "返回",
    action: "正在等待连接…",
    busy: true,
    body: "source-local",
  },
  {
    name: "source-address",
    fixture: "p3-source-address@light",
    title: "添加 Claude",
    labels: sourceLabels,
    active: 2,
    back: "返回",
    action: "等待 Claude 发起连接",
    busy: true,
    body: "address",
  },
  {
    name: "source-approval",
    fixture: "p3-source-approval@light",
    title: "添加 Claude",
    labels: sourceLabels,
    active: 3,
    back: "拒绝",
    action: "允许连接",
    body: "approval",
  },
  {
    name: "source-success",
    fixture: "p3-source-success@light",
    title: "添加 Claude",
    labels: sourceLabels,
    active: 3,
    done: true,
    action: "再添加一个",
    body: "success",
  },
  {
    name: "method",
    fixture: "p3-connection-method@light",
    labels: ["方式", "配置", "就绪"],
    active: 0,
    action: "登录 Cloudflare 并部署",
    body: "method",
  },
  {
    name: "stacked-method",
    fixture: "p3-stacked-method@light",
    labels: ["方式", "配置", "就绪"],
    active: 0,
    action: "登录 Cloudflare 并部署",
    body: "method",
  },
  {
    name: "stacked-relay",
    fixture: "p3-stacked-relay@light",
    labels: connectionLabels,
    active: 1,
    back: "取消",
    action: "进行中",
    busy: true,
    body: "relay",
  },
  {
    name: "stacked-local",
    fixture: "p3-stacked-local@light",
    labels: ["方式 · Claude Code", "配置", "就绪"],
    active: 1,
    back: "返回",
    action: "继续",
    body: "local",
  },
  {
    name: "stacked-join",
    fixture: "p3-stacked-join@light",
    labels: ["方式 · 粘贴中继链接", "配置", "就绪"],
    active: 1,
    back: "返回",
    action: "继续",
    body: "join",
  },
  {
    name: "stacked-own",
    fixture: "p3-stacked-own@light",
    labels: ["方式 · 使用自有地址", "配置", "就绪"],
    active: 1,
    back: "返回",
    action: "保存并启动",
    body: "own",
  },
  {
    name: "stacked-secure",
    fixture: "p3-stacked-secure@light",
    labels: ["方式 · OpenAI Secure Tunnel", "配置", "就绪"],
    active: 1,
    back: "返回",
    action: "保存并启动",
    body: "secure",
  },
  {
    name: "stacked-ready",
    fixture: "p3-stacked-ready@light",
    labels: connectionLabels,
    active: 2,
    done: true,
    action: "用这个连接继续",
    body: "ready",
  },
  {
    name: "ready",
    fixture: "p3-connection-ready-light",
    labels: connectionLabels,
    active: 2,
    done: true,
    action: "为它添加控制源",
    body: "ready",
  },
  {
    name: "relay-login",
    fixture: "p3-connection-login-dark",
    labels: connectionLabels,
    active: 1,
    back: "取消",
    action: "进行中",
    busy: true,
    body: "login",
  },
];

export const onboardingCopy = {
  "title": "添加连接",
  "close": "关闭",
  "continue": "继续",
  "returnPrefix": "完成后回到「添加 ",
  "returnSuffix": "」并自动选中",
  "secureProduct": "ChatGPT",
  "sourceProduct": "Claude"
};
