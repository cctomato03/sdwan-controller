/**
 * 存储工具统一导出
 *
 * ## 主要功能
 *
 * - 导出存储键常量 `StorageConfig`
 * - 导出 `StorageKeyManager` 版本化键管理
 * - 提供 `checkStorageCompatibility`：启动时检测浏览器存储可用性并做数据迁移
 * - 提供一组安全的读写封装（容量超限、禁用隐私模式等异常下不抛错）
 *
 * @module utils/storage
 */

import { StorageConfig } from './storage-config'
import { StorageKeyManager } from './storage-key-manager'

export { StorageConfig, StorageKeyManager }
export type { StorageConfigKey } from './storage-config'

/** 需要迁移/清理的持久化 store 列表 */
const PERSISTED_STORES = ['setting', 'user', 'worktab', 'table']

/** 存储全局可用性标记，供业务代码判断是否需要降级 */
let storageAvailable = true

/**
 * 存储是否可用
 */
export function isStorageAvailable(): boolean {
  return storageAvailable
}

/**
 * 探测 localStorage 是否可写（隐私模式、存储配额耗尽都会抛错）
 */
function probeStorage(): boolean {
  try {
    const probeKey = '__sdwan_storage_probe__'
    localStorage.setItem(probeKey, '1')
    localStorage.removeItem(probeKey)
    return true
  } catch {
    return false
  }
}

/**
 * 启动时检查存储兼容性：可用性探测 + 历史版本数据迁移
 *
 * 在 App 挂载后调用一次即可。探测失败时仅标记不可用并降级，
 * 不抛出异常，保证页面仍能正常渲染。
 */
export function checkStorageCompatibility(): void {
  if (typeof window === 'undefined' || typeof localStorage === 'undefined') {
    storageAvailable = false
    return
  }
  if (!probeStorage()) {
    storageAvailable = false
    // 存储不可用（如隐私模式）：业务仍可运行，仅不持久化
    console.warn('[storage] localStorage 不可用，用户配置将不会持久化')
    return
  }
  storageAvailable = true

  try {
    const manager = new StorageKeyManager()
    // 迁移历史版本数据到当前版本键
    for (const storeId of PERSISTED_STORES) {
      manager.migrate(storeId)
    }
    // 清理遗留旧键，避免 localStorage 无限膨胀
    manager.cleanup(PERSISTED_STORES)
  } catch (error) {
    console.warn('[storage] 存储数据迁移失败，已跳过', error)
  }
}

/**
 * 安全写入
 */
export function safeSetItem(key: string, value: string): boolean {
  try {
    localStorage.setItem(key, value)
    return true
  } catch {
    return false
  }
}

/**
 * 安全读取
 */
export function safeGetItem(key: string): string | null {
  try {
    return localStorage.getItem(key)
  } catch {
    return null
  }
}

/**
 * 安全删除
 */
export function safeRemoveItem(key: string): boolean {
  try {
    localStorage.removeItem(key)
    return true
  } catch {
    return false
  }
}
