<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import AppButton from '../components/AppButton.vue'
import {
  login,
  setup,
  register,
  registerMode,
  setToken,
  setRefreshToken,
  setImgKey,
  setUser,
  ApiError,
  type RegisterMode
} from '../api/client'

const router = useRouter()
const username = ref('')
const password = ref('')
const invite = ref('')
const busy = ref(false)
const error = ref('')
// 三种形态共用一个表单：登录 / 首次初始化 / 邀请码注册
const mode = ref<'login' | 'setup' | 'register'>('login')
const regConf = ref<RegisterMode | null>(null)

// 后端说「开放注册或需要邀请码」才显示注册入口。
// 拿不到就当作没开——多画一个点进去必然失败的按钮比不画更糟。
const canRegister = computed(() => !!regConf.value)

const title = computed(() =>
  mode.value === 'setup' ? '创建管理员账号' : mode.value === 'register' ? '用邀请码注册' : '登录'
)

const hint = computed(() =>
  mode.value === 'setup'
    ? '设置管理员账号和密码。'
    : mode.value === 'register'
      ? regConf.value?.needInvite
        ? '需要管理员发的邀请码。'
        : ''
      : ''
)

onMounted(async () => {
  try {
    regConf.value = await registerMode()
  } catch {
    regConf.value = null
  }
})

async function submit() {
  if (busy.value) return
  error.value = ''
  busy.value = true
  try {
    const resp =
      mode.value === 'register'
        ? await register(username.value, password.value, invite.value)
        : mode.value === 'setup'
          ? await setup(username.value, password.value)
          : await login(username.value, password.value)
    setToken(resp.token)
    setRefreshToken(resp.refreshToken || '')
    setImgKey(resp.imgKey || '')
    setUser(resp.user)
    router.push({ name: 'search' })
  } catch (e) {
    const msg = e instanceof ApiError ? e.message : '操作失败'
    // 两种「状态不对」的错误可以顺手把人送到正确的表单：
    // 已经初始化过还点初始化 → 回登录；邀请码被用掉 → 留在原表单改码
    if (e instanceof ApiError && e.code === 'ALREADY_INITIALIZED') mode.value = 'login'
    error.value = msg
  } finally {
    busy.value = false
  }
}

function switchTo(m: 'login' | 'setup' | 'register') {
  mode.value = m
  error.value = ''
}
</script>

<template>
  <section class="wrap">
    <div class="panel">
      <div class="brand">
        <img class="mark" src="/icon.svg" alt="" />
        <div>
          <p class="name">收藏宝库</p>
          <p class="sub">LOOKSAVER</p>
        </div>
      </div>

      <h1>{{ title }}</h1>
      <p class="hint">{{ hint }}</p>

      <form @submit.prevent="submit">
        <label>
          <span>用户名</span>
          <input v-model="username" autocomplete="username" required />
        </label>
        <label>
          <span>密码</span>
          <input
            v-model="password"
            type="password"
            :autocomplete="mode === 'login' ? 'current-password' : 'new-password'"
            required
          />
        </label>
        <label v-if="mode === 'register' && regConf?.needInvite">
          <span>邀请码</span>
          <input v-model="invite" placeholder="ABCD-EFGH" autocomplete="off" required />
        </label>

        <p v-if="error" class="error">{{ error }}</p>

        <AppButton variant="primary" block :disabled="busy" @click="submit">
          {{ busy ? '处理中…' : mode === 'login' ? '登录' : mode === 'setup' ? '创建并进入' : '注册并进入' }}
        </AppButton>
      </form>

      <div class="switches">
        <button v-if="canRegister && mode !== 'register'" class="switch" type="button" @click="switchTo('register')">
          有邀请码？用邀请码注册
        </button>
        <button v-if="mode !== 'login'" class="switch" type="button" @click="switchTo('login')">
          已经有账号，去登录
        </button>
        <button v-if="mode !== 'setup'" class="switch" type="button" @click="switchTo('setup')">
          首次部署？初始化管理员
        </button>
      </div>
    </div>
  </section>
</template>

<style scoped>
.wrap {
  display: flex;
  justify-content: center;
  padding-top: var(--sp-10);
}

.panel {
  width: 380px;
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: var(--r-12);
  padding: var(--sp-8);
}

.brand {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  margin-bottom: var(--sp-8);
}

.mark {
  width: 34px;
  height: 34px;
  border-radius: var(--r-6);
  display: block;
  flex: none;
}

.name {
  margin: 0;
  font-family: var(--font-serif);
  font-size: var(--fz-h3);
  letter-spacing: 0.06em;
}

.sub {
  margin: 0;
  font-size: 10px;
  letter-spacing: 0.22em;
  color: var(--ink-3);
}

h1 {
  margin: 0 0 var(--sp-2);
  font-family: var(--font-serif);
  font-size: var(--fz-h2);
  font-weight: 600;
}

.hint {
  margin: 0 0 var(--sp-6);
  font-size: var(--fz-body-s);
  color: var(--ink-3);
}

label {
  display: block;
  margin-bottom: var(--sp-4);
}

label span {
  display: block;
  font-size: var(--fz-body-s);
  color: var(--ink-2);
  margin-bottom: 6px;
}

input {
  width: 100%;
  height: 40px;
  padding: 0 var(--sp-3);
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--surface-2);
  color: var(--ink);
  font-size: var(--fz-body);
}

input:focus {
  border-color: var(--accent);
  outline: none;
  background: var(--surface);
}

.error {
  margin: 0 0 var(--sp-3);
  font-size: var(--fz-body-s);
  color: var(--warn);
}

.switches {
  margin-top: var(--sp-4);
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.switch {
  width: 100%;
  background: none;
  border: 0;
  color: var(--ink-3);
  font-size: var(--fz-caption);
  cursor: pointer;
}

.switch:hover {
  color: var(--accent);
}
</style>
