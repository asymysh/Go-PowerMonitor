// ============================================================
// GoPowerMon — Vision UI Dashboard Application
// ============================================================

// ============================================================
// STATE
// ============================================================
const state = {
  view: 'overview',
  detailDevice: null,
  sensors: [],
  devices: {},
  powerSensorIds: [],
  latestReadings: {},
  totalPower: 0,
  sparklines: {},
  charts: {},
  ws: null,
  wsConnected: false,
  settings: { electricity_rate: 10.0, currency: '\u20B9' },
  todayEnergy: { wh: 0, samples: 0 },
  todaySummary: { avg_w: 0, peak_w: 0 },
  monthSummary: { total_wh: 0, cost: 0, peak_w: 0 },
  cardsRendered: false,
  detailRange: '1h',
};

// ============================================================
// DOM REFERENCES
// ============================================================
const dom = {
  loading: document.getElementById('loading'),
  connectionDot: document.getElementById('connection-dot'),
  rateInput: document.getElementById('rate-input'),
  viewOverview: document.getElementById('view-overview'),
  viewDetail: document.getElementById('view-detail'),
  viewEnergy: document.getElementById('view-energy'),
  heroGreeting: document.getElementById('hero-greeting'),
  heroTotalPower: document.getElementById('hero-total-power'),
  heroSecondary: document.getElementById('hero-secondary'),
  miniPower: document.getElementById('mini-power'),
  miniEnergy: document.getElementById('mini-energy'),
  miniCost: document.getElementById('mini-cost'),
  miniTemp: document.getElementById('mini-temp'),
  miniAvg: document.getElementById('mini-avg'),
  deviceGrid: document.getElementById('device-grid'),
  detailTitle: document.getElementById('detail-title'),
  detailTempStats: document.getElementById('detail-temp-stats'),
  btnBack: document.getElementById('btn-back'),
  timeRangeSelector: document.getElementById('time-range-selector'),
  energyTableBody: document.getElementById('energy-table-body'),
};

// ============================================================
// UTILITIES
// ============================================================
function getGreeting() {
  const hour = new Date().getHours();
  if (hour < 12) return 'Good Morning';
  if (hour < 17) return 'Good Afternoon';
  return 'Good Evening';
}

function formatPower(w) {
  if (w == null || isNaN(w)) return '--';
  return Number(w).toFixed(1);
}

function formatTemp(c) {
  if (c == null || isNaN(c)) return '--';
  return Number(c).toFixed(1);
}

function formatEnergy(wh) {
  if (wh == null || isNaN(wh)) return '--';
  return (wh / 1000).toFixed(2);
}

function formatCost(wh, rate) {
  if (wh == null || isNaN(wh)) return '--';
  return (wh / 1000 * rate).toFixed(2);
}

function formatTime(ts) {
  const d = new Date(ts);
  return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', hour12: false });
}

function formatDate(ts) {
  const d = new Date(ts);
  return d.toLocaleDateString('en-US', { month: 'short', day: 'numeric' });
}

function formatDateTime(ts, range) {
  if (range === '7d' || range === '30d') return formatDate(ts);
  return formatTime(ts);
}

function shortenDevice(name) {
  return name
    .replace(/^NVIDIA\s+/i, '')
    .replace(/^AMD\/ATI\s+/i, '')
    .replace(/^AMD\s+/i, '');
}

function getDeviceIcon(deviceName) {
  const lower = deviceName.toLowerCase();
  if (lower.includes('cpu') || lower.includes('ryzen') || lower.includes('core') || lower.includes('processor')) return '\uD83D\uDDA5\uFE0F';
  if (lower.includes('gpu') || lower.includes('gtx') || lower.includes('rtx') || lower.includes('radeon') || lower.includes('rx ') || lower.includes('geforce') || lower.includes('quadro')) return '\uD83C\uDFAE';
  if (lower.includes('ssd') || lower.includes('nvme') || lower.includes('disk') || lower.includes('hdd') || lower.includes('drive') || lower.includes('storage')) return '\uD83D\uDCBE';
  if (lower.includes('vrm') || lower.includes('voltage') || lower.includes('regulator')) return '\uD83D\uDD27';
  if (lower.includes('memory') || lower.includes('ram') || lower.includes('ddr')) return '\uD83E\uDDE0';
  return '\u26A1';
}

function getDeviceIconClass(deviceName) {
  const lower = deviceName.toLowerCase();
  if (lower.includes('cpu') || lower.includes('ryzen') || lower.includes('core') || lower.includes('processor')) return 'stat-icon-green';
  if (lower.includes('gpu') || lower.includes('gtx') || lower.includes('rtx') || lower.includes('radeon') || lower.includes('rx ') || lower.includes('geforce') || lower.includes('quadro')) return 'stat-icon-purple';
  if (lower.includes('ssd') || lower.includes('nvme') || lower.includes('disk') || lower.includes('hdd') || lower.includes('drive') || lower.includes('storage')) return 'stat-icon-blue';
  if (lower.includes('vrm') || lower.includes('voltage') || lower.includes('regulator')) return 'stat-icon-orange';
  if (lower.includes('memory') || lower.includes('ram') || lower.includes('ddr')) return 'stat-icon-cyan';
  return 'stat-icon-cyan';
}

function debounce(fn, delay) {
  let timer;
  return function (...args) {
    clearTimeout(timer);
    timer = setTimeout(() => fn.apply(this, args), delay);
  };
}

function animateValue(element, newValue, decimals) {
  if (!element) return;
  const start = parseFloat(element.textContent) || 0;
  const end = parseFloat(newValue);
  if (isNaN(end)) {
    element.textContent = newValue;
    return;
  }
  if (Math.abs(start - end) < 0.05) {
    element.textContent = end.toFixed(decimals);
    return;
  }
  const duration = 300;
  const startTime = performance.now();
  function step(now) {
    const elapsed = now - startTime;
    const progress = Math.min(elapsed / duration, 1);
    const eased = 1 - Math.pow(1 - progress, 3);
    const current = start + (end - start) * eased;
    element.textContent = current.toFixed(decimals);
    if (progress < 1) requestAnimationFrame(step);
  }
  requestAnimationFrame(step);
}

function escapeHTML(str) {
  const div = document.createElement('div');
  div.textContent = str;
  return div.innerHTML;
}

function escapeAttr(str) {
  return str.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/'/g, '&#39;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
}

function getMaxTemp() {
  let max = null;
  for (const [, deviceInfo] of Object.entries(state.devices)) {
    if (deviceInfo.temp) {
      const label = deviceInfo.temp.label || deviceInfo.temp.name;
      const val = state.latestReadings[label];
      if (val != null && (max == null || val > max)) {
        max = val;
      }
    }
  }
  return max;
}

function getMainTempSensorId() {
  // Prefer CPU temp sensor
  for (const [name, info] of Object.entries(state.devices)) {
    const lower = name.toLowerCase();
    if (info.temp && (lower.includes('cpu') || lower.includes('ryzen') || lower.includes('core') || lower.includes('processor'))) {
      return info.temp.id;
    }
  }
  // Fallback to any temp sensor
  for (const [, info] of Object.entries(state.devices)) {
    if (info.temp) return info.temp.id;
  }
  return null;
}

// ============================================================
// API HELPERS
// ============================================================
async function apiFetch(path) {
  try {
    const resp = await fetch(path);
    if (!resp.ok) throw new Error(resp.statusText);
    return await resp.json();
  } catch (err) {
    console.error('API fetch error:', path, err);
    return null;
  }
}

async function apiPost(path, body) {
  try {
    const resp = await fetch(path, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    });
    if (!resp.ok) throw new Error(resp.statusText);
    return await resp.json();
  } catch (err) {
    console.error('API post error:', path, err);
    return null;
  }
}

// ============================================================
// INIT
// ============================================================
document.addEventListener('DOMContentLoaded', async () => {
  dom.heroGreeting.textContent = getGreeting();

  // 1. Fetch sensors
  const sensors = await apiFetch('/api/sensors');
  if (sensors) {
    state.sensors = sensors;
    groupSensors();
  }

  // 2. Fetch settings
  const settings = await apiFetch('/api/settings');
  if (settings) {
    state.settings = { ...state.settings, ...settings };
    dom.rateInput.value = state.settings.electricity_rate;
  }

  // 3. Connect WebSocket
  connectWebSocket();

  // 4. Fetch today + month summaries in parallel
  const [todaySummary, monthSummary] = await Promise.all([
    apiFetch('/api/summary?period=today'),
    apiFetch('/api/summary?period=month'),
  ]);

  if (todaySummary) {
    if (todaySummary.total_wh != null) state.todayEnergy.wh = todaySummary.total_wh;
    if (todaySummary.avg_w != null) state.todaySummary.avg_w = todaySummary.avg_w;
    if (todaySummary.avg_power != null) state.todaySummary.avg_w = todaySummary.avg_power;
    if (todaySummary.peak_w != null) state.todaySummary.peak_w = todaySummary.peak_w;
    if (todaySummary.peak_power != null) state.todaySummary.peak_w = todaySummary.peak_power;
  }

  if (monthSummary) {
    state.monthSummary.total_wh = monthSummary.total_wh || 0;
    state.monthSummary.cost = monthSummary.cost || (state.monthSummary.total_wh / 1000 * state.settings.electricity_rate);
    state.monthSummary.peak_w = monthSummary.peak_w || monthSummary.peak_power || 0;
  }

  updateHeroSecondary();

  // 5. Fetch overview charts
  await loadOverviewCharts();

  // 6. Hide loading
  dom.loading.classList.add('hidden');
  setTimeout(() => { dom.loading.style.display = 'none'; }, 500);

  // 7. Set up routing
  setupRouting();
  handleRoute();

  // 8. Bind events
  bindEvents();

  // 9. Periodic refresh
  setInterval(refreshTodayEnergy, 30000);
  setInterval(loadOverviewCharts, 300000);
  setInterval(() => { dom.heroGreeting.textContent = getGreeting(); }, 60000);
});

// ============================================================
// SENSOR GROUPING
// ============================================================
function groupSensors() {
  // Backend curates: one power + primary temp per device.
  // Duplicate device names (e.g., two Quadro RTX 4000) get separate entries
  // by detecting _0/_1 label suffixes and appending #1, #2 to the display name.
  state.devices = {};
  state.powerSensorIds = [];

  // First pass: group sensors, handling duplicate device names
  // Track how many power sensors each device name has to detect duplicates
  const devicePowerCount = {};
  for (const sensor of state.sensors) {
    if ((sensor.type || '').toLowerCase() === 'power') {
      devicePowerCount[sensor.device] = (devicePowerCount[sensor.device] || 0) + 1;
    }
  }

  // Track assignment index per device name for numbering duplicates
  const deviceIndex = {};

  for (const sensor of state.sensors) {
    const rawDevice = sensor.device || 'Unknown';
    const sType = (sensor.type || '').toLowerCase();
    const hasDuplicates = (devicePowerCount[rawDevice] || 0) > 1;

    // Determine the display key for this sensor
    let deviceKey;
    if (hasDuplicates && sType === 'power') {
      // Assign numbered key: "NVIDIA Quadro RTX 4000 #1", "#2"
      const idx = (deviceIndex[rawDevice] || 0) + 1;
      deviceIndex[rawDevice] = idx;
      deviceKey = rawDevice + ' #' + idx;
      // Store the key on the sensor so matching temp can find it
      sensor._deviceKey = deviceKey;
    } else if (hasDuplicates && sType === 'temperature') {
      // Match temp to the correct numbered device by label suffix
      // Labels end with _0, _1 etc — extract the index
      const match = (sensor.label || '').match(/_(\d+)$/);
      const idx = match ? parseInt(match[1]) + 1 : 1;
      deviceKey = rawDevice + ' #' + idx;
    } else {
      deviceKey = rawDevice;
    }

    if (!state.devices[deviceKey]) {
      state.devices[deviceKey] = { power: null, temp: null, allTemps: [] };
    }

    if (sType === 'power') {
      state.devices[deviceKey].power = sensor;
      state.powerSensorIds.push(sensor.id);
    } else if (sType === 'temperature') {
      state.devices[deviceKey].allTemps.push(sensor);
      if (!state.devices[deviceKey].temp) {
        state.devices[deviceKey].temp = sensor;
      }
    }
  }

  for (const name of Object.keys(state.devices)) {
    if (!state.sparklines[name]) {
      state.sparklines[name] = { power: [], temp: [] };
    }
  }
}

// ============================================================
// WEBSOCKET
// ============================================================
function connectWebSocket() {
  const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
  const host = window.location.host || 'localhost:11100';
  const url = protocol + '//' + host + '/api/ws';

  try {
    state.ws = new WebSocket(url);
  } catch (err) {
    console.error('WebSocket creation failed:', err);
    scheduleReconnect();
    return;
  }

  state.ws.onopen = () => {
    state.wsConnected = true;
    dom.connectionDot.classList.add('connected');
    dom.connectionDot.title = 'Connected';
  };

  state.ws.onclose = () => {
    state.wsConnected = false;
    dom.connectionDot.classList.remove('connected');
    dom.connectionDot.title = 'Disconnected';
    scheduleReconnect();
  };

  state.ws.onerror = () => {
    state.wsConnected = false;
    dom.connectionDot.classList.remove('connected');
  };

  state.ws.onmessage = (evt) => {
    try {
      const msg = JSON.parse(evt.data);
      handleWSMessage(msg);
    } catch (err) {
      console.error('WS message parse error:', err);
    }
  };
}

function scheduleReconnect() {
  setTimeout(connectWebSocket, 3000);
}

function handleWSMessage(msg) {
  if (msg.readings) {
    state.latestReadings = { ...state.latestReadings, ...msg.readings };
  }
  if (msg.total_power != null) {
    state.totalPower = msg.total_power;
  }

  // Update sparkline buffers
  for (const [deviceName, deviceInfo] of Object.entries(state.devices)) {
    const buf = state.sparklines[deviceName];
    if (!buf) continue;

    if (deviceInfo.power && msg.readings) {
      const label = deviceInfo.power.label || deviceInfo.power.name;
      const val = msg.readings[label];
      if (val != null) {
        buf.power.push(val);
        if (buf.power.length > 60) buf.power = buf.power.slice(-60);
      }
    }

    if (deviceInfo.temp && msg.readings) {
      const label = deviceInfo.temp.label || deviceInfo.temp.name;
      const val = msg.readings[label];
      if (val != null) {
        buf.temp.push(val);
        if (buf.temp.length > 60) buf.temp = buf.temp.slice(-60);
      }
    }
  }

  // Accumulate energy (each message ~ 1 second)
  if (msg.total_power != null) {
    state.todayEnergy.wh += msg.total_power / 3600;
    state.todayEnergy.samples++;
  }

  // Update per-device power history (always, for chart continuity)
  updateDevicePowerHistory();

  // Update visible view
  if (state.view === 'overview') {
    updateDashboard();
    updateCardValues();
    renderDevicePowerChart();
  }
}

// ============================================================
// VIEWS
// ============================================================
function showView(name) {
  dom.viewOverview.hidden = (name !== 'overview');
  dom.viewDetail.hidden = (name !== 'detail');
  dom.viewEnergy.hidden = (name !== 'energy');
  state.view = name;

  document.querySelectorAll('.tab').forEach(tab => {
    tab.classList.toggle('active', tab.dataset.tab === name || (name === 'detail' && tab.dataset.tab === 'overview'));
  });
}

function showOverview() {
  showView('overview');
  dom.heroGreeting.textContent = getGreeting();
  updateDashboard();
  updateHeroSecondary();
  if (!state.cardsRendered) {
    renderDeviceCards();
  }
  updateCardValues();
  updateAllSparklines();
}

async function showDetail(deviceName) {
  state.detailDevice = deviceName;
  showView('detail');
  dom.detailTitle.textContent = shortenDevice(deviceName);
  state.detailRange = '1h';

  document.querySelectorAll('.range-btn').forEach(btn => {
    btn.classList.toggle('active', btn.dataset.range === '1h');
  });

  // Show or hide temp stats row
  const device = state.devices[deviceName];
  if (dom.detailTempStats) {
    dom.detailTempStats.style.display = (device && device.temp) ? '' : 'none';
  }

  await loadDetailCharts(deviceName, '1h');
  updateDetailStats(deviceName);
}

async function showEnergy() {
  showView('energy');

  const [weekData, monthData] = await Promise.all([
    apiFetch('/api/summary?period=week'),
    apiFetch('/api/summary?period=month'),
  ]);

  const rate = state.settings.electricity_rate;

  // Week
  const weekWh = weekData?.total_wh || 0;
  document.getElementById('hero-week-energy').textContent = formatEnergy(weekWh);
  document.getElementById('hero-week-cost').textContent = formatCost(weekWh, rate);

  // Month
  const monthWh = monthData?.total_wh || 0;
  document.getElementById('hero-month-energy').textContent = formatEnergy(monthWh);
  document.getElementById('hero-month-cost').textContent = formatCost(monthWh, rate);

  // 30-day avg power
  const heroAvgPower = document.getElementById('hero-avg-power');
  if (monthData?.avg_power != null) {
    heroAvgPower.textContent = formatPower(monthData.avg_power);
  } else if (monthData?.avg_w != null) {
    heroAvgPower.textContent = formatPower(monthData.avg_w);
  } else {
    heroAvgPower.textContent = '--';
  }

  // Load daily breakdown
  const dailyData = await apiFetch('/api/summary?period=daily');
  if (dailyData && Array.isArray(dailyData.days)) {
    renderEnergyChart(dailyData.days);
    renderEnergyTable(dailyData.days);
  }
}

// ============================================================
// DASHBOARD NUMBERS (Welcome card + Mini stats)
// ============================================================
function updateDashboard() {
  const totalP = formatPower(state.totalPower);
  const todayKwh = formatEnergy(state.todayEnergy.wh);
  const todayCost = formatCost(state.todayEnergy.wh, state.settings.electricity_rate);
  const maxTemp = getMaxTemp();
  const avgW = state.todaySummary.avg_w;

  // Welcome card power
  animateValue(dom.heroTotalPower, totalP, 1);

  // Mini stats
  animateValue(dom.miniPower, totalP, 1);
  animateValue(dom.miniEnergy, todayKwh, 2);
  animateValue(dom.miniCost, todayCost, 2);

  if (maxTemp != null) {
    dom.miniTemp.textContent = formatTemp(maxTemp);
  }

  if (avgW > 0) {
    dom.miniAvg.textContent = avgW.toFixed(0);
  }
}

function updateHeroSecondary() {
  const rate = state.settings.electricity_rate;
  const todayKwh = formatEnergy(state.todayEnergy.wh);
  const todayCost = formatCost(state.todayEnergy.wh, rate);
  const avgW = state.todaySummary.avg_w;
  const monthKwh = (state.monthSummary.total_wh / 1000).toFixed(1);
  const monthCost = (state.monthSummary.total_wh / 1000 * rate).toFixed(0);

  const parts = [];
  parts.push('Today: ' + todayKwh + ' kWh \u00B7 \u20B9' + todayCost);
  if (avgW > 0) parts.push('Avg ' + avgW.toFixed(0) + 'W');
  if (monthKwh > 0) parts.push('This month: ' + monthKwh + ' kWh \u00B7 \u20B9' + monthCost);

  dom.heroSecondary.textContent = parts.length > 0 ? parts.join('  \u00B7  ') : 'Collecting data\u2026';
}

// ============================================================
// DEVICE CARDS
// ============================================================
function renderDeviceCards() {
  dom.deviceGrid.innerHTML = '';

  for (const [deviceName, deviceInfo] of Object.entries(state.devices)) {
    if (!deviceInfo.power && !deviceInfo.temp) continue;

    const card = document.createElement('div');
    card.className = 'device-card';
    card.dataset.device = deviceName;

    const shortName = shortenDevice(deviceName);
    const icon = getDeviceIcon(deviceName);
    const iconClass = getDeviceIconClass(deviceName);

    card.innerHTML =
      '<div class="device-card-header">' +
        '<div class="device-icon-circle ' + iconClass + '">' + icon + '</div>' +
        '<span class="device-name">' + escapeHTML(shortName) + '</span>' +
      '</div>' +
      '<div class="device-values">' +
        '<span class="power-value" data-device="' + escapeAttr(deviceName) + '">--</span>' +
        '<span class="power-unit">W</span>' +
        (deviceInfo.temp
          ? '<span class="temp-value" data-device="' + escapeAttr(deviceName) + '">--</span><span class="temp-unit">\u00B0C</span>'
          : '') +
      '</div>' +
      '<canvas class="device-sparkline" data-device="' + escapeAttr(deviceName) + '"></canvas>' +
      '<div class="device-power-bar-track"><div class="device-power-bar" data-device="' + escapeAttr(deviceName) + '"></div></div>';

    card.addEventListener('click', () => {
      location.hash = '#device/' + encodeURIComponent(deviceName);
    });

    dom.deviceGrid.appendChild(card);
  }

  state.cardsRendered = true;
}

function updateCardValues() {
  const totalP = state.totalPower || 1;

  for (const [deviceName, deviceInfo] of Object.entries(state.devices)) {
    const escaped = CSS.escape(deviceName);
    const powerEl = document.querySelector('.power-value[data-device="' + escaped + '"]');
    const tempEl = document.querySelector('.temp-value[data-device="' + escaped + '"]');
    const barEl = document.querySelector('.device-power-bar[data-device="' + escaped + '"]');
    const card = document.querySelector('.device-card[data-device="' + escaped + '"]');

    if (!card) continue;

    let powerVal = null;
    let tempVal = null;

    if (deviceInfo.power) {
      const label = deviceInfo.power.label || deviceInfo.power.name;
      powerVal = state.latestReadings[label];
    }
    if (deviceInfo.temp) {
      const label = deviceInfo.temp.label || deviceInfo.temp.name;
      tempVal = state.latestReadings[label];
    }

    if (powerEl) {
      const formatted = formatPower(powerVal);
      if (powerEl.textContent !== formatted) {
        powerEl.textContent = formatted;
      }
    }

    if (tempEl) {
      const formatted = formatTemp(tempVal);
      if (tempEl.textContent !== formatted) {
        tempEl.textContent = formatted;
      }
      tempEl.dataset.danger = (tempVal != null && tempVal > 80) ? 'true' : 'false';
    }

    if (barEl && powerVal != null) {
      const pct = Math.min((powerVal / totalP) * 100, 100);
      barEl.style.width = pct.toFixed(1) + '%';
    }

    const isOffline = (powerVal == null || powerVal === 0) && (tempVal == null || tempVal === 0);
    card.classList.toggle('offline', isOffline);

    // Sparkline
    const sparkCanvas = card.querySelector('.device-sparkline');
    if (sparkCanvas && state.sparklines[deviceName]) {
      drawSparkline(sparkCanvas, state.sparklines[deviceName].power, '#01B574');
    }

    // Brief updated flash
    card.classList.remove('updated');
    void card.offsetWidth;
    card.classList.add('updated');
  }
}

function updateAllSparklines() {
  for (const deviceName of Object.keys(state.devices)) {
    const escaped = CSS.escape(deviceName);
    const sparkCanvas = document.querySelector('.device-sparkline[data-device="' + escaped + '"]');
    if (sparkCanvas && state.sparklines[deviceName]) {
      drawSparkline(sparkCanvas, state.sparklines[deviceName].power, '#01B574');
    }
  }
}

// ============================================================
// SPARKLINES (lightweight canvas, no Chart.js)
// ============================================================
function drawSparkline(canvas, data, color) {
  const ctx = canvas.getContext('2d');
  const dpr = window.devicePixelRatio || 1;
  const rect = canvas.getBoundingClientRect();
  const w = rect.width;
  const h = rect.height;

  if (canvas.width !== w * dpr || canvas.height !== h * dpr) {
    canvas.width = w * dpr;
    canvas.height = h * dpr;
    ctx.scale(dpr, dpr);
  }

  ctx.clearRect(0, 0, w, h);

  if (!data || data.length < 2) return;

  const padding = 2;
  const min = Math.min(...data);
  const max = Math.max(...data);
  const range = max - min || 1;

  const stepX = (w - padding * 2) / (data.length - 1);

  // Fill area
  ctx.beginPath();
  for (let i = 0; i < data.length; i++) {
    const x = padding + i * stepX;
    const y = h - padding - ((data[i] - min) / range) * (h - padding * 2);
    if (i === 0) ctx.moveTo(x, y);
    else ctx.lineTo(x, y);
  }

  const gradient = ctx.createLinearGradient(0, 0, 0, h);
  gradient.addColorStop(0, color + '26');
  gradient.addColorStop(1, color + '00');

  ctx.lineTo(padding + (data.length - 1) * stepX, h);
  ctx.lineTo(padding, h);
  ctx.closePath();
  ctx.fillStyle = gradient;
  ctx.fill();

  // Stroke line
  ctx.beginPath();
  for (let i = 0; i < data.length; i++) {
    const x = padding + i * stepX;
    const y = h - padding - ((data[i] - min) / range) * (h - padding * 2);
    if (i === 0) ctx.moveTo(x, y);
    else ctx.lineTo(x, y);
  }
  ctx.strokeStyle = color;
  ctx.lineWidth = 1.5;
  ctx.lineJoin = 'round';
  ctx.stroke();
}

// ============================================================
// CHARTS (Chart.js) — Vision UI styling
// ============================================================
const chartDefaults = {
  gridColor: 'rgba(255, 255, 255, 0.05)',
  tickColor: 'rgba(255, 255, 255, 0.4)',
  fontFamily: "'Plus Jakarta Sans', system-ui, sans-serif",
};

function destroyChart(id) {
  if (state.charts[id]) {
    state.charts[id].destroy();
    delete state.charts[id];
  }
}

function createTimeSeriesChart(canvasId, dataPoints, label, color, unit, range) {
  destroyChart(canvasId);

  const canvas = document.getElementById(canvasId);
  if (!canvas) return;
  const ctx = canvas.getContext('2d');

  const labels = dataPoints.map(p => formatDateTime(p.ts || p.timestamp || p.time, range));
  const values = dataPoints.map(p => p.value != null ? p.value : p.v);

  const wrapperHeight = canvas.parentElement ? canvas.parentElement.clientHeight : 280;

  // Gradient fill
  const fillGradient = ctx.createLinearGradient(0, 0, 0, wrapperHeight);
  if (color === '#01B574') {
    fillGradient.addColorStop(0, 'rgba(1, 181, 116, 0.2)');
    fillGradient.addColorStop(1, 'rgba(1, 181, 116, 0)');
  } else if (color === '#FFB547') {
    fillGradient.addColorStop(0, 'rgba(255, 181, 71, 0.2)');
    fillGradient.addColorStop(1, 'rgba(255, 181, 71, 0)');
  } else {
    fillGradient.addColorStop(0, color + '33');
    fillGradient.addColorStop(1, color + '05');
  }

  const datasets = [{
    label: label,
    data: values,
    borderColor: color,
    backgroundColor: fillGradient,
    borderWidth: 3,
    fill: true,
    tension: 0.4,
    pointRadius: 0,
    pointHitRadius: 10,
  }];

  // Temperature threshold line
  if (unit === '\u00B0C') {
    datasets.push({
      label: 'Threshold (80\u00B0C)',
      data: new Array(values.length).fill(80),
      borderColor: 'rgba(227, 26, 26, 0.4)',
      borderWidth: 1,
      borderDash: [6, 4],
      fill: false,
      pointRadius: 0,
      pointHitRadius: 0,
    });
  }

  state.charts[canvasId] = new Chart(ctx, {
    type: 'line',
    data: {
      labels: labels,
      datasets: datasets,
    },
    options: {
      responsive: true,
      maintainAspectRatio: false,
      interaction: {
        mode: 'index',
        intersect: false,
      },
      plugins: {
        legend: { display: false },
        tooltip: {
          backgroundColor: 'rgba(6, 11, 40, 0.94)',
          titleColor: '#ffffff',
          bodyColor: 'rgba(255, 255, 255, 0.8)',
          borderColor: 'rgba(226, 232, 240, 0.1)',
          borderWidth: 1,
          cornerRadius: 12,
          padding: 12,
          titleFont: { family: chartDefaults.fontFamily, weight: '600' },
          bodyFont: { family: chartDefaults.fontFamily },
          callbacks: {
            label: function (context) {
              if (context.datasetIndex > 0) return null;
              return label + ': ' + (context.parsed.y != null ? context.parsed.y.toFixed(1) : '--') + ' ' + unit;
            },
          },
        },
      },
      scales: {
        x: {
          grid: {
            color: chartDefaults.gridColor,
            drawBorder: false,
          },
          ticks: {
            color: chartDefaults.tickColor,
            font: { family: chartDefaults.fontFamily, size: 11 },
            maxTicksLimit: 10,
            maxRotation: 0,
          },
        },
        y: {
          grid: {
            color: chartDefaults.gridColor,
            drawBorder: false,
          },
          ticks: {
            color: chartDefaults.tickColor,
            font: { family: chartDefaults.fontFamily, size: 11 },
            callback: function (val) { return val + ' ' + unit; },
          },
          beginAtZero: true,
        },
      },
    },
  });
}

function createBarChart(canvasId, labels, values, color) {
  destroyChart(canvasId);

  const canvas = document.getElementById(canvasId);
  if (!canvas) return;
  const ctx = canvas.getContext('2d');

  // Gradient for bars
  const barGradient = ctx.createLinearGradient(0, 0, 0, canvas.parentElement ? canvas.parentElement.clientHeight : 300);
  barGradient.addColorStop(0, color);
  barGradient.addColorStop(1, color + '44');

  state.charts[canvasId] = new Chart(ctx, {
    type: 'bar',
    data: {
      labels: labels,
      datasets: [{
        label: 'Energy (kWh)',
        data: values,
        backgroundColor: barGradient,
        borderColor: color,
        borderWidth: 0,
        borderRadius: 8,
        borderSkipped: false,
        hoverBackgroundColor: color,
      }],
    },
    options: {
      responsive: true,
      maintainAspectRatio: false,
      plugins: {
        legend: { display: false },
        tooltip: {
          backgroundColor: 'rgba(6, 11, 40, 0.94)',
          titleColor: '#ffffff',
          bodyColor: 'rgba(255, 255, 255, 0.8)',
          borderColor: 'rgba(226, 232, 240, 0.1)',
          borderWidth: 1,
          cornerRadius: 12,
          padding: 12,
          titleFont: { family: chartDefaults.fontFamily, weight: '600' },
          bodyFont: { family: chartDefaults.fontFamily },
          callbacks: {
            label: function (context) {
              return 'Energy: ' + (context.parsed.y != null ? context.parsed.y.toFixed(2) : '--') + ' kWh';
            },
          },
        },
      },
      scales: {
        x: {
          grid: {
            color: chartDefaults.gridColor,
            drawBorder: false,
          },
          ticks: {
            color: chartDefaults.tickColor,
            font: { family: chartDefaults.fontFamily, size: 11 },
            maxRotation: 45,
          },
        },
        y: {
          grid: {
            color: chartDefaults.gridColor,
            drawBorder: false,
          },
          ticks: {
            color: chartDefaults.tickColor,
            font: { family: chartDefaults.fontFamily, size: 11 },
            callback: function (val) { return val + ' kWh'; },
          },
          beginAtZero: true,
        },
      },
    },
  });
}

// ============================================================
// MULTI-DEVICE POWER CHART (Live, >25W devices)
// ============================================================
const DEVICE_POWER_COLORS = [
  '#01B574', // green - CPU
  '#0075FF', // blue
  '#FFB547', // orange
  '#868CFF', // purple
  '#E31A1A', // red
  '#00BFFF', // cyan
  '#FF6B9D', // pink
];

const devicePowerHistory = {}; // deviceName -> float64[] (last 120 points)
const LIVE_CHART_POINTS = 120;

function getSignificantPowerDevices() {
  // Return devices with power sensors currently drawing >25W, sorted by wattage descending
  const devices = [];
  for (const [name, info] of Object.entries(state.devices)) {
    if (!info.power) continue;
    const label = info.power.label || info.power.name;
    const val = state.latestReadings[label];
    if (val != null && val > 25) {
      devices.push({ name, label, value: val });
    }
  }
  devices.sort((a, b) => b.value - a.value);
  return devices;
}

function updateDevicePowerHistory() {
  for (const [deviceName, info] of Object.entries(state.devices)) {
    if (!info.power) continue;
    const label = info.power.label || info.power.name;
    const val = state.latestReadings[label];
    if (!devicePowerHistory[deviceName]) devicePowerHistory[deviceName] = [];
    devicePowerHistory[deviceName].push(val != null ? val : 0);
    if (devicePowerHistory[deviceName].length > LIVE_CHART_POINTS) {
      devicePowerHistory[deviceName] = devicePowerHistory[deviceName].slice(-LIVE_CHART_POINTS);
    }
  }
}

function renderDevicePowerChart() {
  const significant = getSignificantPowerDevices();
  if (significant.length === 0) return;

  // Update legend
  const legendEl = document.getElementById('power-chart-legend');
  if (legendEl) {
    legendEl.innerHTML = significant.map((d, i) => {
      const color = DEVICE_POWER_COLORS[i % DEVICE_POWER_COLORS.length];
      return '<span class="chart-legend-item">' +
        '<span class="chart-legend-dot" style="background:' + color + '"></span>' +
        '<span>' + shortenDevice(d.name) + '</span>' +
        '<span class="chart-legend-value">' + formatPower(d.value) + 'W</span>' +
        '</span>';
    }).join('');
  }

  const canvasId = 'chart-device-power';
  const canvas = document.getElementById(canvasId);
  if (!canvas) return;

  // Generate time labels
  const maxLen = Math.max(...significant.map(d => (devicePowerHistory[d.name] || []).length), 2);
  const labels = [];
  const now = new Date();
  for (let i = maxLen - 1; i >= 0; i--) {
    const t = new Date(now.getTime() - i * 1000);
    labels.push(i % 15 === 0 ? t.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false }) : '');
  }

  const datasets = significant.map((d, i) => {
    const color = DEVICE_POWER_COLORS[i % DEVICE_POWER_COLORS.length];
    const history = devicePowerHistory[d.name] || [];
    // Pad to maxLen
    const padded = new Array(maxLen - history.length).fill(null).concat(history);
    return {
      label: shortenDevice(d.name),
      data: padded,
      borderColor: color,
      backgroundColor: 'transparent',
      borderWidth: 2.5,
      fill: false,
      tension: 0.3,
      pointRadius: 0,
      pointHitRadius: 8,
      spanGaps: true,
    };
  });

  // Reuse chart if exists, just update data
  if (state.charts[canvasId]) {
    const chart = state.charts[canvasId];
    chart.data.labels = labels;
    chart.data.datasets = datasets;
    chart.update('none'); // no animation for smooth live updates
    return;
  }

  const ctx = canvas.getContext('2d');
  state.charts[canvasId] = new Chart(ctx, {
    type: 'line',
    data: { labels, datasets },
    options: {
      responsive: true,
      maintainAspectRatio: false,
      animation: false,
      interaction: { mode: 'index', intersect: false },
      plugins: {
        legend: { display: false },
        tooltip: {
          backgroundColor: 'rgba(6, 11, 40, 0.94)',
          titleColor: '#ffffff',
          bodyColor: 'rgba(255, 255, 255, 0.8)',
          borderColor: 'rgba(226, 232, 240, 0.1)',
          borderWidth: 1,
          cornerRadius: 12,
          padding: 12,
          titleFont: { family: chartDefaults.fontFamily, weight: '600' },
          bodyFont: { family: chartDefaults.fontFamily },
          callbacks: {
            label: function (context) {
              return context.dataset.label + ': ' + (context.parsed.y != null ? context.parsed.y.toFixed(1) : '--') + ' W';
            },
          },
        },
      },
      scales: {
        x: {
          grid: { color: 'rgba(255,255,255,0.03)', drawBorder: false },
          ticks: { color: chartDefaults.tickColor, font: { family: chartDefaults.fontFamily, size: 10 }, maxRotation: 0, maxTicksLimit: 8 },
        },
        y: {
          grid: { color: 'rgba(255,255,255,0.05)', drawBorder: false },
          ticks: { color: chartDefaults.tickColor, font: { family: chartDefaults.fontFamily, size: 11 }, callback: v => v + ' W' },
          beginAtZero: true,
        },
      },
    },
  });
}

// ============================================================
// OVERVIEW CHARTS
// ============================================================
async function loadOverviewCharts() {
  await Promise.all([loadOverviewPowerChart(), loadOverviewTempChart()]);
}

async function loadOverviewPowerChart() {
  const data = await apiFetch('/api/history/total-power?range=24h');
  if (data && Array.isArray(data.points)) {
    createTimeSeriesChart('chart-overview-power', data.points, 'Total Power', '#01B574', 'W', '24h');
  } else if (data && Array.isArray(data)) {
    createTimeSeriesChart('chart-overview-power', data, 'Total Power', '#01B574', 'W', '24h');
  }
}

async function loadOverviewTempChart() {
  const sensorId = getMainTempSensorId();
  if (!sensorId) return;
  const data = await apiFetch('/api/history?sensor_id=' + encodeURIComponent(sensorId) + '&range=24h');
  if (data && Array.isArray(data.points)) {
    createTimeSeriesChart('chart-overview-temp', data.points, 'Temperature', '#FFB547', '\u00B0C', '24h');
  } else if (data && Array.isArray(data)) {
    createTimeSeriesChart('chart-overview-temp', data, 'Temperature', '#FFB547', '\u00B0C', '24h');
  }
}

// ============================================================
// DETAIL VIEW
// ============================================================
const MULTI_TEMP_COLORS = ['#FFB547', '#0075FF', '#01B574', '#868CFF', '#FF6B9D'];

async function loadDetailCharts(deviceName, range) {
  const device = state.devices[deviceName];
  if (!device) return;

  // Power chart (single line, same as before)
  if (device.power) {
    const data = await apiFetch('/api/history?sensor_id=' + encodeURIComponent(device.power.id) + '&range=' + range);
    const points = data?.points || (Array.isArray(data) ? data : []);
    if (points.length > 0) {
      createTimeSeriesChart('chart-detail-power', points, 'Power', '#01B574', 'W', range);
      populateStatsFromPoints(points, 'power');
    }
  }

  // Temperature chart — multi-line if device has multiple temp sensors
  const temps = device.allTemps || [];
  if (temps.length > 1) {
    // Fetch all temp histories in parallel
    const tempResults = await Promise.all(
      temps.map(s => apiFetch('/api/history?sensor_id=' + encodeURIComponent(s.id) + '&range=' + range)
        .then(data => ({ sensor: s, points: data?.points || (Array.isArray(data) ? data : []) }))
      )
    );

    // Build multi-dataset chart
    const validResults = tempResults.filter(r => r.points.length > 0);
    if (validResults.length > 0) {
      createMultiTempChart('chart-detail-temp', validResults, range);
      // Stats from primary temp sensor
      populateStatsFromPoints(validResults[0].points, 'temp');
    }
  } else if (temps.length === 1) {
    // Single temp sensor — standard chart
    const data = await apiFetch('/api/history?sensor_id=' + encodeURIComponent(temps[0].id) + '&range=' + range);
    const points = data?.points || (Array.isArray(data) ? data : []);
    if (points.length > 0) {
      createTimeSeriesChart('chart-detail-temp', points, 'Temperature', '#FFB547', '\u00B0C', range);
      populateStatsFromPoints(points, 'temp');
    }
  }
}

function createMultiTempChart(canvasId, results, range) {
  destroyChart(canvasId);
  const canvas = document.getElementById(canvasId);
  if (!canvas) return;
  const ctx = canvas.getContext('2d');

  // Use the longest series for labels
  const longestSeries = results.reduce((a, b) => a.points.length > b.points.length ? a : b);
  const labels = longestSeries.points.map(p => formatDateTime(p.ts || p.timestamp, range));

  const datasets = results.map((r, i) => {
    const color = MULTI_TEMP_COLORS[i % MULTI_TEMP_COLORS.length];
    const values = r.points.map(p => p.value != null ? p.value : p.v);
    // Clean up sensor name for legend
    const name = r.sensor.name || r.sensor.label || ('Sensor ' + (i + 1));
    return {
      label: name,
      data: values,
      borderColor: color,
      backgroundColor: 'transparent',
      borderWidth: 2.5,
      fill: false,
      tension: 0.4,
      pointRadius: 0,
      pointHitRadius: 10,
    };
  });

  // Add 80°C threshold line
  datasets.push({
    label: 'Threshold (80\u00B0C)',
    data: new Array(labels.length).fill(80),
    borderColor: 'rgba(227, 26, 26, 0.3)',
    borderWidth: 1,
    borderDash: [6, 4],
    fill: false,
    pointRadius: 0,
    pointHitRadius: 0,
  });

  state.charts[canvasId] = new Chart(ctx, {
    type: 'line',
    data: { labels, datasets },
    options: {
      responsive: true,
      maintainAspectRatio: false,
      interaction: { mode: 'index', intersect: false },
      plugins: {
        legend: {
          display: true,
          position: 'top',
          align: 'start',
          labels: {
            color: 'rgba(255,255,255,0.7)',
            font: { family: chartDefaults.fontFamily, size: 11 },
            boxWidth: 12,
            boxHeight: 3,
            borderRadius: 2,
            useBorderRadius: true,
            padding: 16,
            filter: (item) => !item.text.includes('Threshold'),
          },
        },
        tooltip: {
          backgroundColor: 'rgba(6, 11, 40, 0.94)',
          titleColor: '#ffffff',
          bodyColor: 'rgba(255, 255, 255, 0.8)',
          borderColor: 'rgba(226, 232, 240, 0.1)',
          borderWidth: 1,
          cornerRadius: 12,
          padding: 12,
          titleFont: { family: chartDefaults.fontFamily, weight: '600' },
          bodyFont: { family: chartDefaults.fontFamily },
          callbacks: {
            label: (ctx) => {
              if (ctx.dataset.label.includes('Threshold')) return null;
              return ctx.dataset.label + ': ' + (ctx.parsed.y != null ? ctx.parsed.y.toFixed(1) : '--') + ' \u00B0C';
            },
          },
        },
      },
      scales: {
        x: {
          grid: { color: 'rgba(255,255,255,0.05)', drawBorder: false },
          ticks: { color: chartDefaults.tickColor, font: { family: chartDefaults.fontFamily, size: 11 }, maxTicksLimit: 10, maxRotation: 0 },
        },
        y: {
          grid: { color: 'rgba(255,255,255,0.05)', drawBorder: false },
          ticks: { color: chartDefaults.tickColor, font: { family: chartDefaults.fontFamily, size: 11 }, callback: v => v + ' \u00B0C' },
          beginAtZero: true,
        },
      },
    },
  });
}

function populateStatsFromPoints(points, type) {
  const values = points.map(p => p.value != null ? p.value : p.v).filter(v => v != null && !isNaN(v));
  if (values.length === 0) return;

  const current = values[values.length - 1];
  const avg = values.reduce((a, b) => a + b, 0) / values.length;
  const peak = Math.max(...values);
  const min = Math.min(...values);

  const curEl = document.getElementById('stat-current-' + type);
  const avgEl = document.getElementById('stat-avg-' + type);
  const peakEl = document.getElementById('stat-peak-' + type);
  const minEl = document.getElementById('stat-min-' + type);

  if (curEl) curEl.textContent = current.toFixed(1);
  if (avgEl) avgEl.textContent = avg.toFixed(1);
  if (peakEl) peakEl.textContent = peak.toFixed(1);
  if (minEl) minEl.textContent = min.toFixed(1);
}

function updateDetailStats(deviceName) {
  const device = state.devices[deviceName];
  if (!device) return;

  if (device.power) {
    const label = device.power.label || device.power.name;
    const val = state.latestReadings[label];
    if (val != null) {
      const el = document.getElementById('stat-current-power');
      if (el) el.textContent = formatPower(val);
    }
  }
  if (device.temp) {
    const label = device.temp.label || device.temp.name;
    const val = state.latestReadings[label];
    if (val != null) {
      const el = document.getElementById('stat-current-temp');
      if (el) el.textContent = formatTemp(val);
    }
  }
}

// ============================================================
// ENERGY VIEW
// ============================================================
function renderEnergyChart(days) {
  const labels = days.map(d => formatDate(d.date || d.day));
  const values = days.map(d => {
    const wh = d.total_wh != null ? d.total_wh : (d.wh || 0);
    return wh / 1000;
  });

  createBarChart('chart-energy-daily', labels, values, '#0075FF');
}

function renderEnergyTable(days) {
  const rate = state.settings.electricity_rate;
  let html = '';

  for (const day of days) {
    const date = formatDate(day.date || day.day);
    const wh = day.total_wh != null ? day.total_wh : (day.wh || 0);
    const kwh = (wh / 1000).toFixed(2);
    const avgW = day.avg_power != null ? day.avg_power.toFixed(1) : (day.avg_w != null ? day.avg_w.toFixed(1) : '--');
    const peakW = day.peak_power != null ? day.peak_power.toFixed(1) : (day.peak_w != null ? day.peak_w.toFixed(1) : '--');
    const cost = (wh / 1000 * rate).toFixed(2);

    html +=
      '<tr>' +
        '<td>' + escapeHTML(date) + '</td>' +
        '<td>' + kwh + '</td>' +
        '<td>' + avgW + '</td>' +
        '<td>' + peakW + '</td>' +
        '<td>\u20B9' + cost + '</td>' +
      '</tr>';
  }

  dom.energyTableBody.innerHTML = html;
}

// ============================================================
// HASH ROUTING
// ============================================================
function setupRouting() {
  window.addEventListener('hashchange', handleRoute);
}

function handleRoute() {
  const hash = location.hash || '#overview';

  if (hash === '#overview' || hash === '#' || hash === '') {
    showOverview();
  } else if (hash === '#energy') {
    showEnergy();
  } else if (hash.startsWith('#device/')) {
    const deviceName = decodeURIComponent(hash.slice(8));
    showDetail(deviceName);
  } else {
    showOverview();
  }
}

// ============================================================
// EVENT BINDINGS
// ============================================================
function bindEvents() {
  dom.btnBack.addEventListener('click', () => {
    location.hash = '#overview';
  });

  dom.timeRangeSelector.addEventListener('click', (e) => {
    const btn = e.target.closest('.range-btn');
    if (!btn) return;
    const range = btn.dataset.range;
    state.detailRange = range;

    document.querySelectorAll('.range-btn').forEach(b => b.classList.remove('active'));
    btn.classList.add('active');

    if (state.detailDevice) {
      loadDetailCharts(state.detailDevice, range);
    }
  });

  const debouncedRateSave = debounce(async (value) => {
    const rate = parseFloat(value);
    if (isNaN(rate) || rate < 0) return;
    state.settings.electricity_rate = rate;
    updateDashboard();
    updateHeroSecondary();
    const result = await apiPost('/api/settings', { electricity_rate: rate });
    if (result) {
      console.log('Rate saved:', rate);
    }
  }, 800);

  dom.rateInput.addEventListener('input', (e) => {
    debouncedRateSave(e.target.value);
  });

  document.querySelectorAll('.tab').forEach(tab => {
    tab.addEventListener('click', () => {
      // hash change handler manages view switching via href
    });
  });

  // Accent color picker
  const accentPicker = document.getElementById('accent-picker');
  if (accentPicker) {
    const saved = localStorage.getItem('gopowermon-accent');
    if (saved) {
      accentPicker.value = saved;
      applyAccent(saved);
    }
    accentPicker.addEventListener('input', (e) => {
      applyAccent(e.target.value);
      localStorage.setItem('gopowermon-accent', e.target.value);
    });
  }

  // Background color picker
  const bgPicker = document.getElementById('bg-picker');
  if (bgPicker) {
    const saved = localStorage.getItem('gopowermon-bg');
    if (saved) {
      bgPicker.value = saved;
      applyBgColor(saved);
    }
    bgPicker.addEventListener('input', (e) => {
      applyBgColor(e.target.value);
      localStorage.setItem('gopowermon-bg', e.target.value);
    });
  }
}

// ============================================================
// THEME
// ============================================================
function applyAccent(color) {
  const root = document.documentElement;
  root.style.setProperty('--accent', color);
  root.style.setProperty('--accent-blue', color);
  root.style.setProperty('--info-color', color);
  root.style.setProperty('--brand-gradient',
    'linear-gradient(135deg, ' + lightenColor(color, 40) + ' 0%, ' + color + ' 100%)');
}

function applyBgColor(color) {
  const root = document.documentElement;
  root.style.setProperty('--bg-base', color);
  // Rebuild the main gradient from the base color
  const lighter = lightenColor(color, 8);
  const darker = darkenColor(color, 5);
  root.style.setProperty('--bg-main',
    'linear-gradient(159.02deg, ' + lighter + ' 14.25%, ' + color + ' 56.45%, ' + darker + ' 86.14%)');
  // Update card background to be a translucent version of the base
  const rgb = hexToRgb(color);
  const op = 0.55;
  root.style.setProperty('--bg-card',
    'linear-gradient(127.09deg, rgba(' + rgb.r + ',' + rgb.g + ',' + rgb.b + ',' + op + ') 19.41%, rgba(' + rgb.r + ',' + rgb.g + ',' + rgb.b + ',' + (op * 0.5) + ') 76.65%)');
}

function lightenColor(hex, percent) {
  const num = parseInt(hex.replace('#', ''), 16);
  const r = Math.min(255, (num >> 16) + Math.round(255 * percent / 100));
  const g = Math.min(255, ((num >> 8) & 0xff) + Math.round(255 * percent / 100));
  const b = Math.min(255, (num & 0xff) + Math.round(255 * percent / 100));
  return '#' + ((1 << 24) + (r << 16) + (g << 8) + b).toString(16).slice(1);
}

function darkenColor(hex, percent) {
  const num = parseInt(hex.replace('#', ''), 16);
  const r = Math.max(0, (num >> 16) - Math.round(255 * percent / 100));
  const g = Math.max(0, ((num >> 8) & 0xff) - Math.round(255 * percent / 100));
  const b = Math.max(0, (num & 0xff) - Math.round(255 * percent / 100));
  return '#' + ((1 << 24) + (r << 16) + (g << 8) + b).toString(16).slice(1);
}

function hexToRgb(hex) {
  const num = parseInt(hex.replace('#', ''), 16);
  return { r: (num >> 16) & 0xff, g: (num >> 8) & 0xff, b: num & 0xff };
}

// ============================================================
// PERIODIC REFRESH
// ============================================================
async function refreshTodayEnergy() {
  const [todayData, monthData] = await Promise.all([
    apiFetch('/api/summary?period=today'),
    apiFetch('/api/summary?period=month'),
  ]);

  if (todayData) {
    if (todayData.total_wh != null) state.todayEnergy.wh = todayData.total_wh;
    if (todayData.avg_w != null) state.todaySummary.avg_w = todayData.avg_w;
    if (todayData.avg_power != null) state.todaySummary.avg_w = todayData.avg_power;
    if (todayData.peak_w != null) state.todaySummary.peak_w = todayData.peak_w;
    if (todayData.peak_power != null) state.todaySummary.peak_w = todayData.peak_power;
  }

  if (monthData) {
    state.monthSummary.total_wh = monthData.total_wh || 0;
    state.monthSummary.cost = monthData.cost || (state.monthSummary.total_wh / 1000 * state.settings.electricity_rate);
  }

  if (state.view === 'overview') {
    updateDashboard();
    updateHeroSecondary();
  }
}
