/*
 * TencentBlueKing is pleased to support the open source community by making
 * 蓝鲸智云 - 混合云管理平台 (BlueKing - Hybrid Cloud Management System) available.
 * Copyright (C) 2022 THL A29 Limited,
 * a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at http://opensource.org/licenses/MIT
 * Unless required by applicable law or agreed to in writing,
 * software distributed under the License is distributed on
 * an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND,
 * either express or implied. See the License for the
 * specific language governing permissions and limitations under the License.
 *
 * We undertake not to change the open source license (MIT license) applicable
 *
 * to the current version of the project delivered to anyone in the future.
 */

package pool

import (
	"sync"

	"github.com/prometheus/procfs"
)

type procUsage struct {
	rssBytes   uint64
	cpuSeconds float64
}

func readProcUsage(pid int) (procUsage, error) {
	proc, err := procfs.NewProc(pid)
	if err != nil {
		return procUsage{}, err
	}
	stat, err := proc.Stat()
	if err != nil {
		return procUsage{}, err
	}
	rss := stat.ResidentMemory()
	if rss < 0 {
		rss = 0
	}
	return procUsage{
		rssBytes:   uint64(rss),
		cpuSeconds: stat.CPUTime(),
	}, nil
}

type procPID struct {
	id  uint64
	pid int
}

// procUsageTracker aggregates plugin process memory (RSS) and maintains a monotonically
// non-decreasing CPU seconds counter across dynamic process replacements and exits.
type procUsageTracker struct {
	mu       sync.Mutex
	readFn   func(pid int) (procUsage, error)
	lastCPU  map[uint64]float64
	totalCPU float64
}

func (t *procUsageTracker) reader() func(pid int) (procUsage, error) {
	if t.readFn != nil {
		return t.readFn
	}
	return readProcUsage
}

func (t *procUsageTracker) collect(pids []procPID) (rssBytes uint64, cpuTotal float64) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.lastCPU == nil {
		t.lastCPU = make(map[uint64]float64, len(pids))
	}

	readFn := t.reader()
	active := make(map[uint64]struct{}, len(pids))
	for _, item := range pids {
		active[item.id] = struct{}{}
		if item.pid <= 0 {
			continue
		}
		u, err := readFn(item.pid)
		if err != nil {
			continue
		}
		rssBytes += u.rssBytes
		t.addCPULocked(item.id, u.cpuSeconds)
	}

	for id := range t.lastCPU {
		if _, ok := active[id]; !ok {
			delete(t.lastCPU, id)
		}
	}
	return rssBytes, t.totalCPU
}

// record snapshots a process's CPU time (e.g. right before closing) so short-lived
// processes replaced between Prometheus scrapes still contribute to cpu_seconds_total.
func (t *procUsageTracker) record(id uint64, pid int) {
	if pid <= 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	u, err := t.reader()(pid)
	if err != nil {
		return
	}
	if t.lastCPU == nil {
		t.lastCPU = make(map[uint64]float64)
	}
	t.addCPULocked(id, u.cpuSeconds)
}

func (t *procUsageTracker) addCPULocked(id uint64, cpuSeconds float64) {
	if cpuSeconds <= 0 {
		return
	}
	prev := t.lastCPU[id]
	if cpuSeconds > prev {
		t.totalCPU += cpuSeconds - prev
		t.lastCPU[id] = cpuSeconds
	}
}
