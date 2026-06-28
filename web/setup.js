// GoPowerMon v2 — Setup Wizard
(function() {
    'use strict';

    let discovered = {};
    let selectedSensors = [];
    let totalPowerSensors = [];
    let currentStep = 0;

    async function init() {
        discovered = await fetchJSON('/api/discover');
        renderSensorList();
    }

    async function fetchJSON(url) {
        const res = await fetch(url);
        return res.json();
    }

    function renderSensorList() {
        const container = document.getElementById('sensor-list');
        container.innerHTML = '';

        for (const [pluginName, sensors] of Object.entries(discovered)) {
            const group = document.createElement('div');
            group.className = 'plugin-group';
            group.innerHTML = `<div class="plugin-group-title">${pluginName}</div>`;

            for (const sensor of sensors) {
                const row = document.createElement('div');
                row.className = 'sensor-row';
                row.innerHTML = `
                    <input type="checkbox" checked data-id="${sensor.id}" data-plugin="${pluginName}">
                    <div class="sensor-info">
                        <div class="sensor-name">${sensor.name}</div>
                        <div class="sensor-device">${sensor.device}</div>
                    </div>
                    <span class="sensor-badge">${sensor.type} (${sensor.unit})</span>
                `;
                group.appendChild(row);
            }
            container.appendChild(group);
        }
    }

    function gatherSelectedSensors() {
        selectedSensors = [];
        const checkboxes = document.querySelectorAll('#sensor-list input[type="checkbox"]');
        for (const cb of checkboxes) {
            if (cb.checked) {
                const pluginName = cb.dataset.plugin;
                const sensorId = cb.dataset.id;
                const sensors = discovered[pluginName] || [];
                const sensor = sensors.find(s => s.id === sensorId);
                if (sensor) selectedSensors.push(sensor);
            }
        }
    }

    function renderPowerSensorList() {
        const container = document.getElementById('power-sensor-list');
        container.innerHTML = '';

        const powerSensors = selectedSensors.filter(s => s.type === 'power');
        if (powerSensors.length === 0) {
            container.innerHTML = '<p style="color:var(--warning)">No power sensors selected. Go back and select at least one power sensor.</p>';
            return;
        }

        for (const sensor of powerSensors) {
            const option = document.createElement('div');
            option.className = 'power-sensor-option';
            option.innerHTML = `
                <input type="checkbox" value="${sensor.id}" id="pwr-${sensor.id}">
                <label for="pwr-${sensor.id}">${sensor.device} — ${sensor.name} (${sensor.unit})</label>
            `;
            container.appendChild(option);
        }

        // Auto-check if there's a "system_total" or "total" sensor
        const autoCheck = powerSensors.find(s => s.id.includes('total') || s.name.toLowerCase().includes('total'));
        if (autoCheck) {
            const cb = container.querySelector(`input[value="${autoCheck.id}"]`);
            if (cb) cb.checked = true;
        }
    }

    function gatherTotalPowerSensors() {
        totalPowerSensors = [];
        const checkboxes = document.querySelectorAll('#power-sensor-list input[type="checkbox"]');
        for (const cb of checkboxes) {
            if (cb.checked) totalPowerSensors.push(cb.value);
        }
    }

    function renderSummary() {
        const container = document.getElementById('summary-content');
        const powerNames = totalPowerSensors.map(id => {
            const s = selectedSensors.find(s => s.id === id);
            return s ? `${s.device} / ${s.name}` : id;
        });

        container.innerHTML = `
            <div class="summary-item"><span>Sensors</span><span class="summary-value">${selectedSensors.length} selected</span></div>
            <div class="summary-item"><span>Power sensors</span><span class="summary-value">${selectedSensors.filter(s => s.type === 'power').length}</span></div>
            <div class="summary-item"><span>Temperature sensors</span><span class="summary-value">${selectedSensors.filter(s => s.type === 'temperature').length}</span></div>
            <div class="summary-item"><span>Total Power =</span><span class="summary-value">${powerNames.join(' + ') || 'None'}</span></div>
        `;

        renderPreviewTiles();
    }

    function renderPreviewTiles() {
        const container = document.getElementById('preview-tiles');
        const tiles = generateDefaultTiles();
        container.innerHTML = '';

        for (const tile of tiles) {
            const el = document.createElement('div');
            el.className = 'preview-tile';
            el.innerHTML = `
                <div class="preview-tile-title">${tile.title}</div>
                <div class="preview-tile-type">${tile.type}</div>
            `;
            container.appendChild(el);
        }
    }

    function generateDefaultTiles() {
        const tiles = [];
        let id = 1;

        // System power gauge (if total power formula is set)
        if (totalPowerSensors.length > 0) {
            tiles.push({
                id: `t${id++}`, title: 'System Power', type: 'gauge',
                sensors: totalPowerSensors,
                position: { row: 0, col: 0, width: 2, height: 1 }
            });
        }

        // Group by device for stat cards
        const devices = {};
        for (const s of selectedSensors) {
            if (!devices[s.device]) devices[s.device] = [];
            devices[s.device].push(s);
        }

        let col = 2;
        for (const [device, sensors] of Object.entries(devices)) {
            if (sensors.length > 0) {
                tiles.push({
                    id: `t${id++}`, title: device.split(' ').slice(0, 2).join(' '), type: 'stat-card',
                    sensors: sensors.map(s => s.id),
                    position: { row: 0, col: col % 4, width: 1, height: 1 }
                });
                col++;
            }
        }

        // Temperature multi-line
        const tempSensors = selectedSensors.filter(s => s.type === 'temperature');
        if (tempSensors.length > 0) {
            tiles.push({
                id: `t${id++}`, title: 'Temperatures', type: 'multi-line',
                sensors: tempSensors.map(s => s.id),
                position: { row: 1, col: 0, width: 2, height: 1 }
            });
        }

        // Power history
        const powerSensors = selectedSensors.filter(s => s.type === 'power');
        if (powerSensors.length > 0) {
            tiles.push({
                id: `t${id++}`, title: 'Power History', type: 'history',
                sensors: powerSensors.map(s => s.id),
                position: { row: 1, col: 2, width: 2, height: 1 }
            });
        }

        // Cost summary
        if (totalPowerSensors.length > 0) {
            tiles.push({
                id: `t${id++}`, title: 'Energy Cost', type: 'cost-summary',
                sensors: totalPowerSensors,
                position: { row: 2, col: 0, width: 4, height: 1 }
            });
        }

        return tiles;
    }

    // --- Step Navigation ---
    window.nextStep = function() {
        if (currentStep === 0) {
            gatherSelectedSensors();
            if (selectedSensors.length === 0) {
                alert('Select at least one sensor.');
                return;
            }
            renderPowerSensorList();
        } else if (currentStep === 1) {
            gatherTotalPowerSensors();
            renderSummary();
        }
        currentStep++;
        updateStepUI();
    };

    window.prevStep = function() {
        currentStep--;
        updateStepUI();
    };

    function updateStepUI() {
        document.querySelectorAll('.step').forEach((el, i) => {
            el.classList.toggle('active', i === currentStep);
        });
        document.querySelectorAll('.step-dot').forEach((el, i) => {
            el.classList.toggle('active', i === currentStep);
            el.classList.toggle('done', i < currentStep);
        });
    }

    // --- Finish ---
    window.finishSetup = async function() {
        gatherTotalPowerSensors();
        const tiles = generateDefaultTiles();

        const config = {
            sensors: selectedSensors,
            total_power_sensors: totalPowerSensors,
            tiles: tiles
        };

        await fetch('/api/config', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(config)
        });

        // Redirect to dashboard
        window.location.href = '/web/index.html';
    };

    document.addEventListener('DOMContentLoaded', init);
})();
