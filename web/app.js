// GoPowerMon v2 — Configurable Tile Dashboard
(function() {
    'use strict';

    let config = null;
    let ws = null;
    let latestReadings = {};
    let editMode = false;
    let history = {}; // sensor_id -> [values] (last 60 readings for sparklines/charts)
    let editingTile = null;
    let dragSrcTile = null;

    const MAX_HISTORY = 120;

    // --- Init ---
    async function init() {
        config = await fetchJSON('/api/config');
        renderDashboard();
        connectWS();
        setupEditMode();
        setupTileEditor();
        document.getElementById('btn-setup').addEventListener('click', () => {
            window.location.href = '/web/setup.html';
        });
    }

    // --- Fetch helpers ---
    async function fetchJSON(url) {
        const res = await fetch(url);
        return res.json();
    }

    // --- WebSocket ---
    function connectWS() {
        const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
        ws = new WebSocket(`${proto}//${location.host}/api/ws`);
        ws.onmessage = (e) => {
            const data = JSON.parse(e.data);
            latestReadings = data.readings;
            document.getElementById('total-power').textContent = `${Math.round(data.total_power)} W`;

            // Append to history
            for (const [id, val] of Object.entries(data.readings)) {
                if (!history[id]) history[id] = [];
                history[id].push(val);
                if (history[id].length > MAX_HISTORY) history[id].shift();
            }

            updateTiles();
        };
        ws.onclose = () => setTimeout(connectWS, 2000);
    }

    // --- Render Dashboard ---
    function renderDashboard() {
        const dashboard = document.getElementById('dashboard');
        dashboard.innerHTML = '';

        for (const tile of config.tiles) {
            const el = createTileElement(tile);
            dashboard.appendChild(el);
        }
    }

    function createTileElement(tile) {
        const el = document.createElement('div');
        el.className = 'tile';
        el.dataset.id = tile.id;
        el.style.gridColumn = `span ${tile.position.width}`;
        el.style.gridRow = `span ${tile.position.height || 1}`;
        el.draggable = true;

        el.innerHTML = `
            <div class="tile-header">
                <span class="tile-title">${tile.title}</span>
                <button class="tile-edit-btn" data-id="${tile.id}">✏️</button>
            </div>
            <div class="tile-body" id="body-${tile.id}"></div>
        `;

        // Drag events
        el.addEventListener('dragstart', onDragStart);
        el.addEventListener('dragover', onDragOver);
        el.addEventListener('dragleave', onDragLeave);
        el.addEventListener('drop', onDrop);
        el.addEventListener('dragend', onDragEnd);

        // Edit button
        el.querySelector('.tile-edit-btn').addEventListener('click', () => openTileEditor(tile.id));

        return el;
    }

    // --- Update Tiles ---
    function updateTiles() {
        for (const tile of config.tiles) {
            const body = document.getElementById(`body-${tile.id}`);
            if (!body) continue;

            switch (tile.type) {
                case 'gauge': renderGauge(body, tile); break;
                case 'stat-card': renderStatCard(body, tile); break;
                case 'multi-line': renderMultiLine(body, tile); break;
                case 'history': renderHistory(body, tile); break;
                case 'cost-summary': renderCostSummary(body, tile); break;
            }
        }
    }

    function renderGauge(body, tile) {
        const sensorId = tile.sensors[0];
        const val = latestReadings[sensorId] || 0;
        const sensor = config.sensors.find(s => s.id === sensorId);
        const unit = sensor ? sensor.unit : '';
        body.innerHTML = `<div class="gauge-value">${Math.round(val)}<span class="gauge-unit">${unit}</span></div>`;
    }

    function renderStatCard(body, tile) {
        let html = '<div class="stat-card-items">';
        for (const sensorId of tile.sensors) {
            const val = latestReadings[sensorId];
            const sensor = config.sensors.find(s => s.id === sensorId);
            if (!sensor) continue;
            const displayVal = val !== undefined ? val.toFixed(1) : '--';
            html += `<div class="stat-item">
                <span class="stat-label">${sensor.name}</span>
                <span class="stat-value">${displayVal} ${sensor.unit}</span>
            </div>`;
        }
        html += '</div>';
        body.innerHTML = html;
    }

    function renderMultiLine(body, tile) {
        if (!body.querySelector('canvas')) {
            body.innerHTML = '<div class="chart-container"><canvas></canvas></div>';
        }
        const canvas = body.querySelector('canvas');
        const ctx = canvas.getContext('2d');
        const container = body.querySelector('.chart-container');
        canvas.width = container.clientWidth * 2;
        canvas.height = container.clientHeight * 2;
        ctx.scale(2, 2);

        const w = container.clientWidth;
        const h = container.clientHeight;
        ctx.clearRect(0, 0, w, h);

        const colors = ['#6366f1', '#22c55e', '#f59e0b', '#ef4444', '#8b5cf6'];
        let colorIdx = 0;

        for (const sensorId of tile.sensors) {
            const data = history[sensorId] || [];
            if (data.length < 2) continue;

            const min = Math.min(...data);
            const max = Math.max(...data);
            const range = max - min || 1;

            ctx.strokeStyle = colors[colorIdx % colors.length];
            ctx.lineWidth = 1.5;
            ctx.beginPath();

            for (let i = 0; i < data.length; i++) {
                const x = (i / (MAX_HISTORY - 1)) * w;
                const y = h - ((data[i] - min) / range) * (h - 10) - 5;
                if (i === 0) ctx.moveTo(x, y);
                else ctx.lineTo(x, y);
            }
            ctx.stroke();
            colorIdx++;
        }
    }

    function renderHistory(body, tile) {
        // Same as multi-line with time axis labels
        renderMultiLine(body, tile);
    }

    function renderCostSummary(body, tile) {
        const sensorId = tile.sensors[0];
        const currentW = latestReadings[sensorId] || 0;
        const hist = history[sensorId] || [];
        const avgW = hist.length > 0 ? hist.reduce((a, b) => a + b, 0) / hist.length : currentW;
        const runningHours = hist.length / 3600;
        const whUsed = avgW * runningHours;
        const kwhRate = 10; // ₹/kWh default

        body.innerHTML = `<div class="cost-grid">
            <div><div class="cost-item-value">${Math.round(currentW)} W</div><div class="cost-item-label">Current</div></div>
            <div><div class="cost-item-value">${Math.round(avgW)} W</div><div class="cost-item-label">Average</div></div>
            <div><div class="cost-item-value">₹${(whUsed / 1000 * kwhRate).toFixed(2)}</div><div class="cost-item-label">Est. Cost (session)</div></div>
        </div>`;
    }

    // --- Edit Mode ---
    function setupEditMode() {
        const btnEdit = document.getElementById('btn-edit');
        const btnAdd = document.getElementById('btn-add-tile');

        btnEdit.addEventListener('click', () => {
            editMode = !editMode;
            document.getElementById('dashboard').classList.toggle('edit-mode', editMode);
            btnAdd.classList.toggle('hidden', !editMode);
            btnEdit.textContent = editMode ? '✅ Done' : '✏️ Edit';

            if (!editMode) saveConfigToServer();
        });

        btnAdd.addEventListener('click', addNewTile);
    }

    function addNewTile() {
        const id = 't' + Date.now();
        const tile = {
            id,
            title: 'New Tile',
            type: 'stat-card',
            sensors: [config.sensors[0]?.id || ''],
            position: { row: 0, col: 0, width: 1, height: 1 }
        };
        config.tiles.push(tile);
        renderDashboard();
        openTileEditor(id);
    }

    // --- Drag & Drop ---
    function onDragStart(e) {
        if (!editMode) { e.preventDefault(); return; }
        dragSrcTile = e.currentTarget;
        dragSrcTile.classList.add('dragging');
        e.dataTransfer.effectAllowed = 'move';
        e.dataTransfer.setData('text/plain', e.currentTarget.dataset.id);
    }

    function onDragOver(e) {
        if (!editMode) return;
        e.preventDefault();
        e.dataTransfer.dropEffect = 'move';
        e.currentTarget.classList.add('drag-over');
    }

    function onDragLeave(e) {
        e.currentTarget.classList.remove('drag-over');
    }

    function onDrop(e) {
        e.preventDefault();
        e.currentTarget.classList.remove('drag-over');
        if (!editMode || !dragSrcTile) return;

        const srcId = dragSrcTile.dataset.id;
        const dstId = e.currentTarget.dataset.id;
        if (srcId === dstId) return;

        // Swap positions in config
        const srcIdx = config.tiles.findIndex(t => t.id === srcId);
        const dstIdx = config.tiles.findIndex(t => t.id === dstId);
        if (srcIdx === -1 || dstIdx === -1) return;

        [config.tiles[srcIdx], config.tiles[dstIdx]] = [config.tiles[dstIdx], config.tiles[srcIdx]];
        renderDashboard();
    }

    function onDragEnd(e) {
        e.currentTarget.classList.remove('dragging');
        dragSrcTile = null;
    }

    // --- Tile Editor Modal ---
    function setupTileEditor() {
        document.getElementById('edit-save').addEventListener('click', saveTileEdit);
        document.getElementById('edit-delete').addEventListener('click', deleteTile);
        document.getElementById('edit-cancel').addEventListener('click', closeTileEditor);
    }

    function openTileEditor(tileId) {
        const tile = config.tiles.find(t => t.id === tileId);
        if (!tile) return;
        editingTile = tile;

        document.getElementById('edit-title').value = tile.title;
        document.getElementById('edit-type').value = tile.type;

        // Sensor checkboxes
        const container = document.getElementById('edit-sensors');
        container.innerHTML = '';
        for (const sensor of config.sensors) {
            const checked = tile.sensors.includes(sensor.id) ? 'checked' : '';
            container.innerHTML += `<label><input type="checkbox" value="${sensor.id}" ${checked}> ${sensor.device} / ${sensor.name} (${sensor.unit})</label>`;
        }

        document.getElementById('tile-editor').classList.remove('hidden');
    }

    function saveTileEdit() {
        if (!editingTile) return;
        editingTile.title = document.getElementById('edit-title').value;
        editingTile.type = document.getElementById('edit-type').value;

        const checkboxes = document.querySelectorAll('#edit-sensors input[type="checkbox"]');
        editingTile.sensors = [];
        for (const cb of checkboxes) {
            if (cb.checked) editingTile.sensors.push(cb.value);
        }

        closeTileEditor();
        renderDashboard();
    }

    function deleteTile() {
        if (!editingTile) return;
        config.tiles = config.tiles.filter(t => t.id !== editingTile.id);
        closeTileEditor();
        renderDashboard();
    }

    function closeTileEditor() {
        editingTile = null;
        document.getElementById('tile-editor').classList.add('hidden');
    }

    // --- Config persistence ---
    async function saveConfigToServer() {
        await fetch('/api/config', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(config)
        });
    }

    // --- Boot ---
    document.addEventListener('DOMContentLoaded', init);
})();
