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
	"context"
	"testing"
	"time"

	pluginschema "hcm/cmd/hc-service/logics/iac-plugin/schema"
	"hcm/cmd/hc-service/logics/iac-plugin/tf-plugin/discovery"
	"hcm/cmd/hc-service/logics/tfruntime"
	coreplugin "hcm/pkg/api/core/plugin"
	dsset "hcm/pkg/client/data-service"
	"hcm/pkg/criteria/enumor"
	"hcm/pkg/kit"
	cvt "hcm/pkg/tools/converter"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func tfRecord(name, version string, state enumor.IaCPluginState) coreplugin.IaCPlugin {
	return coreplugin.IaCPlugin{
		PluginName:    name,
		PluginVersion: version,
		Protocol:      enumor.IaCPluginProtocolTFProvider,
		State:         state,
	}
}

// TestEnabledPlugins 验证插件启用判定规则：按语义化版本取最高已完成版本，忽略 init/failed 及非 tf_provider 记录。
func TestEnabledPlugins(t *testing.T) {
	enabled := enumor.IaCPluginStateEnabled
	disabled := enumor.IaCPluginStateDisabled
	init := enumor.IaCPluginStateInit
	failed := enumor.IaCPluginStateFailed

	cases := []struct {
		name    string
		records []coreplugin.IaCPlugin
		want    []string
	}{
		{
			name:    "single enabled",
			records: []coreplugin.IaCPlugin{tfRecord("a", "1.0.0", enabled)},
			want:    []string{"a"},
		},
		{
			name:    "disabled highest hides older enabled",
			records: []coreplugin.IaCPlugin{tfRecord("a", "1.0.0", enabled), tfRecord("a", "1.1.0", disabled)},
		},
		{
			name:    "init and failed are ignored",
			records: []coreplugin.IaCPlugin{tfRecord("a", "1.0.0", enabled), tfRecord("a", "2.0.0", init), tfRecord("a", "3.0.0", failed)},
			want:    []string{"a"},
		},
		{
			name: "non-tf protocol is ignored",
			records: []coreplugin.IaCPlugin{
				{PluginName: "a", PluginVersion: "1.0.0", Protocol: enumor.IaCPluginProtocolHTTP, State: enabled},
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := collectEnabledPlugins(c.records)
			require.NoError(t, err)
			for _, name := range c.want {
				assert.True(t, got[name], "%s should be enabled", name)
			}
			assert.Len(t, got, len(c.want))
		})
	}

	// 版本号不合法时不做判断，调用方据此跳过本轮，而不是在不确定的数据上关池。
	_, err := collectEnabledPlugins([]coreplugin.IaCPlugin{tfRecord("a", "not-a-version", enabled)})
	assert.Error(t, err)
}

// newTestPluginRegistry 构造最小测试注册表，仅用于不触发真实拉起进程的生命周期单测。
func newTestPluginRegistry(t *testing.T) *PluginRegistry {
	t.Helper()

	cli := &dsset.Client{}
	schemaMgr := pluginschema.NewSchemaManager(cli, 0)
	t.Cleanup(schemaMgr.Close)

	entries := map[string]discovery.PluginEntry{
		"tcloud": {PluginName: "tcloud", PluginVersion: "1.0.0", ExecPath: "/bin/fake"},
	}
	r, err := NewPluginRegistry(cli, schemaMgr, entries, PluginRegistryOptions{
		Pool:              PoolConfig{MaxProcesses: 2},
		CheckInterval:     time.Hour,
		MaxTotalProcesses: 2,
	})
	require.NoError(t, err)

	t.Cleanup(func() { _ = r.Close(context.Background()) })
	return r
}

// TestPluginRegistrySyncAfterClose PluginRegistry 关闭后再执行同步不会登记新池。
func TestPluginRegistrySyncAfterClose(t *testing.T) {
	r := newTestPluginRegistry(t)
	require.NoError(t, r.Close(context.Background()))

	require.NoError(t, r.syncPools(kit.New(), map[string]bool{"tcloud": true}))

	_, err := r.GetPool("tcloud")
	assert.ErrorIs(t, err, ErrPluginNotEnabled)
}

// TestNewPluginRegistryRejectsInvalidConfig 池参数不合法时创建注册表就失败，服务据此拒绝启动，而不是等到建池时才发现。
func TestNewPluginRegistryRejectsInvalidConfig(t *testing.T) {
	cli := &dsset.Client{}
	schemaMgr := pluginschema.NewSchemaManager(cli, 0)
	t.Cleanup(schemaMgr.Close)
	valid := PluginRegistryOptions{Pool: PoolConfig{MaxProcesses: 4}, CheckInterval: time.Second, MaxTotalProcesses: 4}

	_, err := NewPluginRegistry(cli, schemaMgr, nil, valid)
	assert.NoError(t, err)

	tooManyUnbound := valid
	tooManyUnbound.Pool.MinUnbindProcesses = 5
	_, err = NewPluginRegistry(cli, schemaMgr, nil, tooManyUnbound)
	assert.ErrorContains(t, err, "minUnbindProcesses")

	noInterval := valid
	noInterval.CheckInterval = 0
	_, err = NewPluginRegistry(cli, schemaMgr, nil, noInterval)
	assert.Error(t, err)

	_, err = NewPluginRegistry(nil, schemaMgr, nil, valid)
	assert.Error(t, err, "data service client is required")

	_, err = NewPluginRegistry(cli, nil, nil, valid)
	assert.Error(t, err, "schema manager is required")

	badOverride := valid
	badOverride.Pool.MinUnbindProcesses = 2
	badOverride.Overrides = map[string]PoolOverride{"alicloud": {MaxProcesses: 1}}
	_, err = NewPluginRegistry(cli, schemaMgr, nil, badOverride)
	assert.ErrorContains(t, err, "alicloud")

	goodOverride := badOverride
	goodOverride.Overrides = map[string]PoolOverride{"alicloud": {MaxProcesses: 1, MinUnbindProcesses: cvt.ValToPtr(0)}}
	_, err = NewPluginRegistry(cli, schemaMgr, nil, goodOverride)
	assert.NoError(t, err)
}

func TestNewPluginRegistryMaxTotalProcesses(t *testing.T) {
	entries := map[string]discovery.PluginEntry{
		"tencentcloud": {PluginName: "tencentcloud"},
		"alicloud":     {PluginName: "alicloud"},
	}
	opts := PluginRegistryOptions{
		Pool:              PoolConfig{MaxProcesses: 4},
		Overrides:         map[string]PoolOverride{"undeployed": {MaxProcesses: 8}},
		CheckInterval:     time.Second,
		MaxTotalProcesses: 8,
	}
	cli := &dsset.Client{}
	schemaMgr := pluginschema.NewSchemaManager(cli, 0)
	t.Cleanup(schemaMgr.Close)

	r, err := NewPluginRegistry(cli, schemaMgr, entries, opts)
	require.NoError(t, err)
	require.NoError(t, r.Close(context.Background()))

	opts.Overrides["tencentcloud"] = PoolOverride{MaxProcesses: 6}
	_, err = NewPluginRegistry(cli, schemaMgr, entries, opts)
	assert.ErrorContains(t, err, "exceeds maxTotalProcesses 8")
}

// TestPluginPoolConfig verifies per-plugin overrides.
func TestPluginPoolConfig(t *testing.T) {
	opts := PluginRegistryOptions{
		Pool: PoolConfig{MaxProcesses: 4, MaxLeasesPerProcess: 4, MinUnbindProcesses: 2, ConfigureTimeout: time.Minute},
		Overrides: map[string]PoolOverride{
			"tencentcloud": {MaxProcesses: 6},
			"alicloud":     {MaxProcesses: 2, MinUnbindProcesses: cvt.ValToPtr(1), MaxLeasesPerProcess: 8},
		},
	}

	tencent := opts.poolConfig("tencentcloud")
	assert.Equal(t, 6, tencent.MaxProcesses)
	assert.Equal(t, 4, tencent.MaxLeasesPerProcess, "unset item keeps the default")
	assert.Equal(t, 2, tencent.MinUnbindProcesses)
	assert.Equal(t, time.Minute, tencent.ConfigureTimeout, "items that cannot be overridden stay the same")

	ali := opts.poolConfig("alicloud")
	assert.Equal(t, PoolConfig{MaxProcesses: 2, MaxLeasesPerProcess: 8, MinUnbindProcesses: 1,
		ConfigureTimeout: time.Minute}, ali)

	assert.Equal(t, opts.Pool, opts.poolConfig("other"), "plugin without override uses the default")
	assert.Equal(t, 4, opts.Pool.MaxProcesses, "default is not modified by overrides")
}

// TestPluginRegistryStatsFollowsPoolLifecycle 汇总采集器随 r.pools 变化实时更新，停用关池后不再上报旧池，重建后采集新池。
func TestPluginRegistryStatsFollowsPoolLifecycle(t *testing.T) {
	r := newTestPluginRegistry(t)

	first := pickPool(t, 2, 4, procSpec{id: 1, state: stateRunning, inflight: 1})
	r.pools["tcloud"] = first

	s := r.stats()
	require.Contains(t, s, "tcloud")
	assert.Equal(t, 2, s["tcloud"].MaxProcesses)
	assert.Equal(t, 1, s["tcloud"].InflightLeases)
	assert.Equal(t, 1, s["tcloud"].Processes[string(stateRunning)])

	require.NoError(t, r.syncPools(kit.New(), map[string]bool{}))
	assert.True(t, first.closed)
	assert.Empty(t, r.stats(), "disabled pool should disappear from stats immediately")

	r.pools["tcloud"] = pickPool(t, 6, 4, procSpec{id: 1, state: stateRunning, inflight: 2})
	s = r.stats()
	require.Contains(t, s, "tcloud")
	assert.Equal(t, 6, s["tcloud"].MaxProcesses)
	assert.Equal(t, 2, s["tcloud"].InflightLeases)
}

// TestPluginRegistrySyncDoesNotRecreateClosingPool 旧池未彻底关完前不会重建同名池，关完后才允许重建。
func TestPluginRegistrySyncDoesNotRecreateClosingPool(t *testing.T) {
	r := newTestPluginRegistry(t)
	old := pickPool(t, 1, 1, procSpec{id: 1, state: stateRunning, key: "A"})
	old.procs[1].manager = tfruntime.NewProcessManager("test", "", nil, "", "")
	r.pools["tcloud"] = old

	// 停用但旧池进程未确认退出：GetPool 立刻不可见，但旧池仍保留在表里占住同名槽位。
	assert.Error(t, r.syncPools(kit.New(), map[string]bool{}))
	_, err := r.GetPool("tcloud")
	assert.ErrorIs(t, err, ErrPluginNotEnabled)
	assert.Same(t, old, r.pools["tcloud"])

	// 旧池未关完时重新启用，不得新建同名池。
	assert.Error(t, r.syncPools(kit.New(), map[string]bool{"tcloud": true}))
	assert.Same(t, old, r.pools["tcloud"])
	_, err = r.GetPool("tcloud")
	assert.ErrorIs(t, err, ErrPluginNotEnabled)

	// 旧池残留进程退出后，关闭成功并移出旧池；下一轮即可重建。
	old.poolLock.Lock()
	delete(old.procs, 1)
	old.poolLock.Unlock()
	require.NoError(t, r.syncPools(kit.New(), map[string]bool{"tcloud": true}))
	assert.NotContains(t, r.pools, "tcloud")

	require.NoError(t, r.syncPools(kit.New(), map[string]bool{"tcloud": true}))
	recreated, err := r.GetPool("tcloud")
	require.NoError(t, err)
	assert.NotSame(t, old, recreated)
}
