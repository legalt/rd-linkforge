class APIError extends Error {
  constructor(status, code, message) {
    super(message || `Request failed with status ${status}`)
    this.name = 'APIError'
    this.status = status
    this.code = code || 'request_failed'
  }
}

window.linkforgeApp = function () {
  return {
    token: '',
    tokenExpiresAt: 0,
    sessionTimer: null,
    authMode: 'login',
    authBusy: false,
    authError: '',
    credentials: { email: '', password: '' },
    activeTab: 'live',
    tabs: [
      { id: 'live', label: 'Links & Live' },
      { id: 'links', label: 'Create link' },
      { id: 'analytics', label: 'Analytics' },
      { id: 'operations', label: 'API & Ops' }
    ],
    health: 'checking',
    links: [],
    nextCursor: '',
    linksBusy: false,
    createBusy: false,
    createError: '',
    createErrorCode: '',
    create: { target: '', alias: '', expiresAt: '' },
    statsCode: '',
    granularity: 'hour',
    series: [],
    topItems: [],
    topN: 10,
    liveStatus: 'offline',
    liveEvents: [],
    liveClicks: Object.create(null),
    socket: null,
    reconnectTimer: null,
    toast: { message: '', type: 'success', timer: null },

    get userLabel() {
      return this.credentials.email || this.jwtSubject || 'Link owner'
    },

    get jwtSubject() {
      try {
        const payload = JSON.parse(atob(this.token.split('.')[1].replace(/-/g, '+').replace(/_/g, '/')))
        return payload.sub || ''
      } catch (_) {
        return ''
      }
    },

    get initials() {
      const label = this.userLabel
      return label.slice(0, 2).toUpperCase()
    },

    get activeLinks() {
      return this.links.filter((item) => !this.isExpired(item)).length
    },

    get liveStatusLabel() {
      return { live: 'Stream connected', connecting: 'Connecting', reconnecting: 'Reconnecting', offline: 'Stream offline' }[this.liveStatus]
    },

    async init() {
      this.token = localStorage.getItem('linkforge.token') || ''
      this.tokenExpiresAt = Number(localStorage.getItem('linkforge.token_expires_at') || 0)
      this.credentials.email = localStorage.getItem('linkforge.email') || ''
      if (this.token && this.tokenExpiresAt && Date.now() >= this.tokenExpiresAt) {
        this.clearSession()
      }
      this.syncTabFromHash()
      window.addEventListener('hashchange', () => this.syncTabFromHash())
      window.addEventListener('pagehide', () => this.disconnectLive())
      window.addEventListener('pageshow', (event) => {
        if (event.persisted) this.connectLive()
      })
      window.addEventListener('storage', (event) => {
        if (event.key === 'linkforge.token' && event.newValue === null && this.token) {
          this.disconnectLive()
          location.replace('/')
        }
      })
      await Promise.all([this.checkHealth(), this.token && this.loadDashboard()])
    },

    syncTabFromHash() {
      const id = location.hash.replace(/^#\/?/, '')
      this.activeTab = this.tabs.some((tab) => tab.id === id) ? id : 'live'
    },

    selectTab(id) {
      if (id === this.activeTab) return
      this.activeTab = id
      location.hash = id
      window.scrollTo(0, 0)
    },

    handleTabKey(event) {
      const current = this.tabs.findIndex((tab) => tab.id === this.activeTab)
      const last = this.tabs.length - 1
      const next = {
        ArrowLeft: current === 0 ? last : current - 1,
        ArrowRight: current === last ? 0 : current + 1,
        Home: 0,
        End: last
      }[event.key]
      if (typeof next !== 'number') return
      event.preventDefault()
      const { id } = this.tabs[next]
      this.selectTab(id)
      document.getElementById(`tab-${id}`)?.focus()
    },

    async request(path, options = {}) {
      const headers = new Headers(options.headers || {})
      headers.set('Accept', 'application/json')
      if (this.token) headers.set('Authorization', `Bearer ${this.token}`)
      if (options.body && !headers.has('Content-Type')) headers.set('Content-Type', 'application/json')
      const response = await fetch(path, { ...options, headers })
      if (response.status === 204) return null
      const contentType = response.headers.get('Content-Type') || ''
      const payload = contentType.includes('json') ? await response.json() : null
      if (!response.ok) {
        const detail = payload?.error || {}
        if (response.status === 401 && !path.includes('/auth/')) {
          this.clearSession()
          this.notify('Your session expired. Sign in again.', 'error')
        }
        throw new APIError(response.status, detail.code, detail.message)
      }
      return payload
    },

    async submitAuth() {
      this.authError = ''
      if (!this.credentials.email || this.credentials.password.length < 8) {
        this.authError = 'Enter a valid email and a password of at least 8 characters.'
        return
      }
      this.authBusy = true
      try {
        if (this.authMode === 'register') {
          await this.request('/api/v1/auth/register', { method: 'POST', body: JSON.stringify(this.credentials) })
        }
        const session = await this.request('/api/v1/auth/login', { method: 'POST', body: JSON.stringify(this.credentials) })
        this.token = session.access_token
        this.tokenExpiresAt = Date.now() + session.expires_in * 1000
        localStorage.setItem('linkforge.token', this.token)
        localStorage.setItem('linkforge.token_expires_at', String(this.tokenExpiresAt))
        localStorage.setItem('linkforge.email', this.credentials.email)
        this.credentials.password = ''
        await this.loadDashboard()
        this.notify(this.authMode === 'register' ? 'Account created. Welcome to Linkforge.' : 'Signed in successfully.')
      } catch (error) {
        this.authError = this.errorMessage(error)
      } finally {
        this.authBusy = false
      }
    },

    async loadDashboard() {
      clearTimeout(this.sessionTimer)
      if (this.tokenExpiresAt) {
        this.sessionTimer = setTimeout(() => this.expireSession(), Math.max(0, this.tokenExpiresAt - Date.now()))
      }
      this.connectLive()
      await Promise.all([this.loadLinks(true), this.loadTop()])
    },

    async loadLinks(reset = false) {
      if (this.linksBusy) return
      this.linksBusy = true
      try {
        const query = new URLSearchParams({ limit: '20' })
        if (!reset && this.nextCursor) query.set('cursor', this.nextCursor)
        const page = await this.request(`/api/v1/links?${query}`)
        const loaded = new Set(reset ? [] : this.links.map((item) => item.code))
        this.links = reset ? page.items : [...this.links, ...page.items.filter((item) => !loaded.has(item.code))]
        this.nextCursor = page.next_cursor || ''
        if (!this.links.some((item) => item.code === this.statsCode && !this.isExpired(item))) {
          this.statsCode = this.links.find((item) => !this.isExpired(item))?.code || ''
          await this.loadSeries()
        }
      } catch (error) {
        this.notify(this.errorMessage(error), 'error')
      } finally {
        this.linksBusy = false
      }
    },

    loadMore() {
      return this.loadLinks(false)
    },

    async createLink() {
      this.createError = ''
      this.createErrorCode = ''
      if (!this.create.target) {
        this.createErrorCode = 'validation_failed'
        this.createError = 'A destination URL is required.'
        return
      }
      this.createBusy = true
      try {
        const body = { target: this.create.target }
        if (this.create.alias) body.alias = this.create.alias
        if (this.create.expiresAt) body.expires_at = new Date(this.create.expiresAt).toISOString()
        const link = await this.request('/api/v1/links', { method: 'POST', body: JSON.stringify(body) })
        this.links = [link, ...this.links]
        if (!this.statsCode) this.openStats(link.code)
        this.create = { target: '', alias: '', expiresAt: '' }
        await this.copyShort(link)
        this.notify(`/${link.code} created and copied.`)
      } catch (error) {
        this.createErrorCode = error.code || 'request_failed'
        this.createError = this.errorMessage(error)
      } finally {
        this.createBusy = false
      }
    },

    async deleteLink(code) {
      if (!window.confirm(`Delete /${code}? Existing short URLs will stop working.`)) return
      try {
        await this.request(`/api/v1/links/${encodeURIComponent(code)}`, { method: 'DELETE' })
        this.links = this.links.filter((item) => item.code !== code)
        if (this.statsCode === code) this.openStats(this.links.find((item) => !this.isExpired(item))?.code || '')
        this.notify(`/${code} deleted.`)
      } catch (error) {
        this.notify(this.errorMessage(error), 'error')
      }
    },

    async loadSeries() {
      const { statsCode, granularity } = this
      this.series = []
      if (!statsCode) return
      try {
        const query = new URLSearchParams({ granularity })
        const data = await this.request(`/api/v1/links/${encodeURIComponent(statsCode)}/stats?${query}`)
        if (this.statsCode === statsCode && this.granularity === granularity) this.series = data.buckets || []
      } catch (error) {
        if (this.statsCode === statsCode && this.granularity === granularity) this.notify(this.errorMessage(error), 'error')
      }
    },

    async loadTop() {
      try {
        const data = await this.request(`/api/v1/stats/top?n=${this.topN}`)
        this.topItems = data.items || []
      } catch (error) {
        if (this.token) this.notify(this.errorMessage(error), 'error')
      }
    },

    async openStats(code) {
      this.statsCode = code
      await this.loadSeries()
    },

    async refreshStats() {
      await Promise.all([this.loadSeries(), this.loadTop()])
    },

    connectLive() {
      if (!this.token || this.socket) return
      if (this.tokenExpiresAt && Date.now() >= this.tokenExpiresAt) {
        this.expireSession()
        return
      }
      clearTimeout(this.reconnectTimer)
      this.reconnectTimer = null
      this.liveStatus = 'connecting'
      const protocol = location.protocol === 'https:' ? 'wss:' : 'ws:'
      const url = `${protocol}//${location.host}/ws/live?token=${encodeURIComponent(this.token)}`
      const socket = new WebSocket(url)
      this.socket = socket
      socket.addEventListener('open', () => {
        if (this.socket === socket) this.liveStatus = 'live'
      })
      socket.addEventListener('message', (message) => {
        if (this.socket !== socket) return
        try {
          const event = JSON.parse(message.data)
          if (event?.type !== 'click' || typeof event.code !== 'string' || !event.code) return
          event.id = crypto.randomUUID?.() || `${Date.now()}-${Math.random()}`
          this.liveClicks[event.code] = (this.liveClicks[event.code] ?? 0) + 1
          this.liveEvents = [event, ...this.liveEvents].slice(0, 50)
        } catch (_) {
          this.notify('Received an invalid live event.', 'error')
        }
      })
      socket.addEventListener('close', (event) => {
        if (this.socket !== socket) return
        this.socket = null
        if (event.code === 4401) {
          this.expireSession()
          return
        }
        this.liveStatus = 'reconnecting'
        this.reconnectTimer = setTimeout(() => this.connectLive(), 2000)
      })
    },

    async sendLiveClick(item) {
      if (this.liveStatus !== 'live' || this.isExpired(item)) return
      try {
        const response = await fetch(`/${encodeURIComponent(item.code)}`, { redirect: 'manual', cache: 'no-store' })
        if (response.type === 'opaqueredirect' || response.status === 302) return
        const detail = { 404: 'Link not found.', 410: 'This link has expired.' }
        this.notify(detail[response.status] || `Unexpected response: HTTP ${response.status}.`, 'error')
      } catch (error) {
        this.notify(this.errorMessage(error), 'error')
      }
    },

    disconnectLive() {
      clearTimeout(this.reconnectTimer)
      this.reconnectTimer = null
      const socket = this.socket
      this.socket = null
      if (socket) socket.close(1000, 'client disconnect')
      this.liveStatus = 'offline'
    },

    expireSession() {
      this.clearSession()
      this.notify('Your session expired. Sign in again.', 'error')
    },

    async checkHealth() {
      try {
        const response = await fetch('/healthz', { headers: { Accept: 'application/json' } })
        this.health = response.ok ? 'ok' : 'error'
      } catch (_) {
        this.health = 'error'
      }
    },

    logout() {
      this.clearSession()
      localStorage.removeItem('linkforge.email')
      localStorage.removeItem('authorized') // Older Swagger UI builds persisted their own authorization.
      location.replace('/')
    },

    clearSession() {
      this.disconnectLive()
      clearTimeout(this.sessionTimer)
      this.sessionTimer = null
      this.liveEvents = []
      this.liveClicks = Object.create(null)
      this.links = []
      this.nextCursor = ''
      this.statsCode = ''
      this.series = []
      this.topItems = []
      this.token = ''
      this.tokenExpiresAt = 0
      localStorage.removeItem('linkforge.token')
      localStorage.removeItem('linkforge.token_expires_at')
    },

    isExpired(item) {
      return Boolean(item.expires_at && new Date(item.expires_at).getTime() <= Date.now())
    },

    shortURL(item) {
      return `${location.origin}/${encodeURIComponent(item.code)}`
    },

    async copyShort(item, showToast = false) {
      await this.copyText(this.shortURL(item), showToast)
    },

    async copyText(value, showToast = true) {
      try {
        await navigator.clipboard.writeText(value)
        if (showToast) this.notify('Copied to clipboard.')
      } catch (_) {
        const input = document.createElement('textarea')
        input.value = value
        input.style.position = 'fixed'
        input.style.opacity = '0'
        document.body.appendChild(input)
        input.select()
        document.execCommand('copy')
        input.remove()
        if (showToast) this.notify('Copied to clipboard.')
      }
    },

    formatTime(value) {
      return new Intl.DateTimeFormat(undefined, { hour: '2-digit', minute: '2-digit', second: '2-digit' }).format(new Date(value))
    },

    bucketLabel(value) {
      const options = this.granularity === 'day' ? { month: 'short', day: 'numeric' } : { hour: '2-digit', minute: '2-digit' }
      return new Intl.DateTimeFormat(undefined, options).format(new Date(value))
    },

    chartHeight(clicks) {
      const max = Math.max(...this.series.map((item) => item.clicks), 1)
      return Math.max(3, Math.round((clicks / max) * 100))
    },

    topWidth(clicks) {
      const max = Math.max(...this.topItems.map((item) => item.clicks), 1)
      return Math.max(4, Math.round((clicks / max) * 100))
    },

    humanErrorCode(code) {
      return { alias_taken: 'Alias already taken', validation_failed: 'Check the link details', email_taken: 'Email already registered' }[code] || 'Could not complete request'
    },

    errorMessage(error) {
      if (error instanceof APIError) {
        if (error.code === 'alias_taken') return 'Choose another custom alias and try again.'
        if (error.code === 'email_taken') return 'This email already has an account. Try signing in.'
        if (error.code === 'unauthorized') return 'The email or password is incorrect.'
        if (error.code === 'validation_failed') return error.message || 'Check the values and try again.'
        return error.message
      }
      return navigator.onLine ? 'The service could not be reached. Try again.' : 'You appear to be offline.'
    },

    notify(message, type = 'success') {
      clearTimeout(this.toast.timer)
      this.toast = { message, type, timer: setTimeout(() => { this.toast.message = '' }, 3200) }
    }
  }
}
