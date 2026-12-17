<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { KeepAlive } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import HealthBar from './components/HealthBar.vue'
import AppToast from './components/AppToast.vue'
import ConfirmHost from './components/ConfirmHost.vue'
import CommandPalette from './components/CommandPalette.vue'
import { clearAuth, getToken, getUser, logout as apiLogout } from './api/client'
import { theme, toggleTheme } from './lib/theme'

const router = useRouter()
const route = useRoute()
// 阅读页要沉浸式：藏掉全站导航，把整屏留给正文
const isReader = computed(() => route.name === 'reader')
const isAdmin = computed(() => getUser()?.role === 'admin')
// 登录页不该带导航和「退出」：上一版在未登录时也照常显示，
// 点哪个都会被打回登录页，看起来像坏了。
const loggedIn = computed(() => {
  void route.fullPath // 跟着路由重算，登录/退出都会换路由
  return !!getToken()
})

const paletteOpen = ref(false)

function onHotkey(e: KeyboardEvent) {
  const mod = e.ctrlKey || e.metaKey
  if (mod && (e.key === 'k' || e.key === 'K')) {
    e.preventDefault()
    paletteOpen.value = !paletteOpen.value
  }
}

async function logout() {
  // 服务端只是确认一下（没有会话表），本地三个 key 必须清干净，
  // 否则下次进来会带着过期令牌被判 401
  await apiLogout()
  router.push({ name: 'login' })
}

// 令牌过期时由 api/client 发出事件，这里统一踢回登录页
function onUnauthorized() {
  clearAuth()
  if (route.name !== 'login') router.push({ name: 'login' })
}

onMounted(() => {
  window.addEventListener('looksaver:unauthorized', onUnauthorized)
  window.addEventListener('keydown', onHotkey)
})
onUnmounted(() => {
  window.removeEventListener('looksaver:unauthorized', onUnauthorized)
  window.removeEventListener('keydown', onHotkey)
})
</script>

<template>
  <div class="shell">
    <header v-if="!isReader && loggedIn" class="nav">
      <div class="nav-inner">
        <RouterLink class="brand" to="/">
          <img class="brand-mark" src="/icon.svg" alt="" />
          <span class="brand-name">收藏宝库</span>
          <span class="brand-sub">LookSaver</span>
        </RouterLink>

        <nav class="nav-links">
          <RouterLink to="/">搜索</RouterLink>
          <RouterLink to="/discover">发现</RouterLink>
          <RouterLink to="/shelf">书架</RouterLink>
          <RouterLink to="/library">影库</RouterLink>
          <RouterLink to="/music">音仓</RouterLink>
          <RouterLink to="/live">直播</RouterLink>
          <span class="split" aria-hidden="true" />
          <RouterLink to="/tasks">任务</RouterLink>
          <RouterLink to="/drives">网盘</RouterLink>
          <RouterLink v-if="isAdmin" to="/shares">频道源</RouterLink>
          <RouterLink v-if="isAdmin" to="/sources">来源</RouterLink>
          <RouterLink v-if="isAdmin" to="/settings">设置</RouterLink>
        </nav>

        <div class="nav-right">
          <button class="jump" type="button" title="Ctrl / ⌘ + K" @click="paletteOpen = true">
            <svg viewBox="0 0 24 24" aria-hidden="true">
              <circle cx="11" cy="11" r="6" fill="none" stroke="currentColor" stroke-width="1.8" />
              <path d="M15.4 15.4L20 20" stroke="currentColor" stroke-width="1.8" fill="none" />
            </svg>
            <span>跳转</span>
            <kbd>Ctrl K</kbd>
          </button>
          <button
            class="icon-btn"
            type="button"
            :aria-label="theme === 'dark' ? '切到浅色' : '切到深色'"
            :title="theme === 'dark' ? '切到浅色' : '切到深色'"
            @click="toggleTheme"
          >
            <svg v-if="theme === 'dark'" viewBox="0 0 24 24" aria-hidden="true">
              <circle cx="12" cy="12" r="4.2" fill="currentColor" />
              <path
                d="M12 3v2.2M12 18.8V21M3 12h2.2M18.8 12H21M5.6 5.6l1.6 1.6M16.8 16.8l1.6 1.6M18.4 5.6l-1.6 1.6M7.2 16.8l-1.6 1.6"
                stroke="currentColor"
                stroke-width="1.7"
                fill="none"
                stroke-linecap="round"
              />
            </svg>
            <svg v-else viewBox="0 0 24 24" aria-hidden="true">
              <path d="M20 14.5A8.2 8.2 0 019.6 4a8.4 8.4 0 106.6 12.4c1.4.2 2.7 0 3.8-.6z" fill="currentColor" />
            </svg>
          </button>
          <HealthBar />
          <button class="ghost" type="button" @click="logout">退出</button>
        </div>
      </div>
    </header>

    <main class="main" :class="{ bare: isReader }">
      <RouterView v-slot="{ Component }">
        <!--
          找书页缓存起来：搜完一次切去书架/任务/网盘再回来，结果还在原地。
          不加这层的话，路由一离开组件就销毁，回来等于空白页，得重新抓 12 秒。
        -->
        <KeepAlive :include="['SearchPage']">
          <component :is="Component" />
        </KeepAlive>
      </RouterView>
    </main>

    <AppToast />
    <ConfirmHost />
    <CommandPalette :open="paletteOpen" @close="paletteOpen = false" />
  </div>
</template>

<style scoped>
.shell {
  min-height: 100vh;
  display: flex;
  flex-direction: column;
}

.nav {
  height: var(--nav-h);
  background: var(--surface);
  border-bottom: 1px solid var(--line);
  position: sticky;
  top: 0;
  z-index: 20;
}

.nav-inner {
  max-width: var(--content-max);
  height: 100%;
  margin: 0 auto;
  padding: 0 var(--sp-6);
  display: flex;
  align-items: center;
  gap: var(--sp-8);
}

.brand {
  display: flex;
  align-items: baseline;
  gap: var(--sp-2);
}

.brand-mark {
  width: 26px;
  height: 26px;
  border-radius: var(--r-6);
  display: block;
  flex: none;
  align-self: center;
}

.brand-name {
  font-family: var(--font-serif);
  font-size: var(--fz-h3);
  letter-spacing: 0.04em;
}

.brand-sub {
  font-size: var(--fz-caption);
  color: var(--ink-3);
  letter-spacing: 0.08em;
}

.nav-links {
  display: flex;
  gap: var(--sp-6);
  font-size: var(--fz-body);
}

.nav-links a {
  color: var(--ink-2);
  padding: var(--sp-1) 0;
  border-bottom: 1px solid transparent;
}

.nav-links a.router-link-active {
  color: var(--ink);
  border-bottom-color: var(--accent);
}

.nav-links a.disabled {
  color: var(--ink-3);
  cursor: not-allowed;
}

.nav-right {
  margin-left: auto;
  display: flex;
  align-items: center;
  gap: var(--sp-2);
}

/* 内容 / 管理 两组之间一条细线，避免十来个入口糊成一片 */
.split {
  width: 1px;
  align-self: center;
  height: 14px;
  background: var(--line);
}

.jump {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 4px 8px;
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--surface-2);
  color: var(--ink-3);
  font-size: var(--fz-caption);
  cursor: pointer;
  transition: border-color 0.15s ease, color 0.15s ease;
}

.jump:hover {
  border-color: var(--ink-3);
  color: var(--ink-2);
}

.jump svg {
  width: 13px;
  height: 13px;
}

.jump kbd {
  padding: 0 4px;
  border: 1px solid var(--line);
  border-radius: 3px;
  background: var(--surface);
  font-family: inherit;
  font-size: 10px;
  line-height: 1.6;
}

.icon-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  padding: 0;
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: transparent;
  color: var(--ink-2);
  cursor: pointer;
  transition: border-color 0.15s ease, color 0.15s ease;
}

.icon-btn:hover {
  border-color: var(--ink-3);
  color: var(--ink);
}

.icon-btn svg {
  width: 15px;
  height: 15px;
}

.ghost {
  border: 1px solid var(--line);
  background: transparent;
  color: var(--ink-2);
  font-size: var(--fz-body-s);
  padding: 5px 12px;
  border-radius: var(--r-6);
  cursor: pointer;
}

.ghost:hover {
  border-color: var(--ink-3);
  color: var(--ink);
}

.main {
  flex: 1;
  max-width: var(--content-max);
  width: 100%;
  margin: 0 auto;
  padding: var(--sp-10) var(--sp-6) var(--sp-14);
}

/* 阅读页：外层不再留白，整屏交给 ReaderPage */
.main.bare {
  max-width: none;
  padding: 0;
}

/* 手机 / 窄窗口：原来的顶栏是给 1100px 设计的，390px 下品牌名会折成三行、
   导航每个字一行，还得横向滚动。这里整体收一档，导航改成可横滑的一行。 */
@media (max-width: 720px) {
  /* 顶栏改成两行：第一行品牌 + 搜索/主题/退出，第二行导航自动换行。
     11 个入口靠横滑太隐蔽，390px 下根本看不出后面还有书架、影库、音仓。 */
  .nav {
    height: auto;
  }

  .nav-inner {
    flex-wrap: wrap;
    padding: 6px var(--sp-3);
    gap: 4px var(--sp-3);
  }

  .brand {
    flex: none;
    align-items: center;
    gap: 6px;
  }

  .brand-name {
    font-size: var(--fz-body);
    white-space: nowrap;
  }

  /* 英文名在这个宽度纯占地方 */
  .brand-sub {
    display: none;
  }

  .brand-mark {
    width: 22px;
    height: 22px;
  }

  /* 导航独占第二行，允许换行：全部入口都在明面上，不用猜能不能滑 */
  .nav-links {
    order: 3;
    flex: 1 0 100%;
    flex-wrap: wrap;
    gap: 2px var(--sp-3);
    overflow: visible;
    white-space: nowrap;
  }

  .nav-links a {
    flex: none;
    padding: 3px 0;
    font-size: var(--fz-body-s);
  }

  .nav-right {
    gap: var(--sp-1);
  }

  /* 窄屏只留放大镜和小太阳，文字版本挤不下 */
  .jump span,
  .jump kbd,
  .split {
    display: none;
  }

  .jump,
  .icon-btn {
    padding: 4px 6px;
    width: auto;
    height: 26px;
  }

  .nav-right .ghost {
    padding: 4px 8px;
    font-size: var(--fz-caption);
    white-space: nowrap;
  }

  .main {
    padding: var(--sp-5) var(--sp-3) var(--sp-12);
  }
}
</style>
