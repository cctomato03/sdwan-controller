/**
 * 版本化存储键管理器
 *
 * ## 主要功能
 *
 * - 为 pinia-plugin-persistedstate 生成带版本前缀的存储键
 * - 键格式：`sys-v{version}-{storeId}`，例如 `sys-v1.0.0-setting`
 * - 版本升级时自动把旧版本数据迁移到新键，避免用户配置丢失
 * - 清理历史版本遗留键，防止 localStorage 无限膨胀
 *
 * ## 迁移策略
 *
 * 当前版本键不存在时，依次尝试历史版本键；找到首个存在的旧数据即迁移，
 * 迁移成功后删除旧键。旧键列表可随版本迭代在 `LEGACY_VERSIONS` 中补充。
 *
 * @module utils/storage/storage-key-manager
 */

import { StorageConfig } from './storage-config'

/** 存储键前缀 */
const STORAGE_PREFIX = 'sys'

/** 当前存储版本；升级破坏性结构变更时递增 */
const STORAGE_VERSION = '1.0.0'

/** 历史版本列表（按从新到旧排列），用于自动迁移 */
const LEGACY_VERSIONS: string[] = []

/**
 * 版本化存储键管理器
 */
export class StorageKeyManager {
  private readonly prefix: string
  private readonly version: string
  private readonly legacyVersions: string[]

  constructor(
    prefix: string = STORAGE_PREFIX,
    version: string = STORAGE_VERSION,
    legacyVersions: string[] = LEGACY_VERSIONS
  ) {
    this.prefix = prefix
    this.version = version
    this.legacyVersions = legacyVersions
  }

  /**
   * 获取当前版本的存储键
   *
   * @param storeId pinia store 的 id
   * @returns 形如 `sys-v1.0.0-setting` 的键名
   */
  getStorageKey(storeId: string): string {
    return `${this.prefix}-v${this.version}-${storeId}`
  }

  /**
   * 获取指定版本的存储键
   */
  getVersionedKey(storeId: string, version: string): string {
    return `${this.prefix}-v${version}-${storeId}`
  }

  /**
   * 当前版本
   */
  getVersion(): string {
    return this.version
  }

  /**
   * 迁移单个 store 的持久化数据
   *
   * 当前版本键已存在则直接返回；否则从历史版本键中迁移首个存在的数据。
   *
   * @param storeId pinia store 的 id
   * @returns 是否发生了迁移
   */
  migrate(storeId: string): boolean {
    if (typeof localStorage === 'undefined') {
      return false
    }
    const currentKey = this.getStorageKey(storeId)
    if (localStorage.getItem(currentKey) !== null) {
      return false
    }
    for (const oldVersion of this.legacyVersions) {
      const oldKey = this.getVersionedKey(storeId, oldVersion)
      const data = localStorage.getItem(oldKey)
      if (data === null) {
        continue
      }
      localStorage.setItem(currentKey, data)
      localStorage.removeItem(oldKey)
      return true
    }
    return false
  }

  /**
   * 清理所有非当前版本的遗留存储键
   *
   * @param storeIds 需要清理的 store id 列表
   * @returns 被清理的键名
   */
  cleanup(storeIds: string[]): string[] {
    if (typeof localStorage === 'undefined') {
      return []
    }
    const removed: string[] = []
    const versions = [...this.legacyVersions]
    for (const storeId of storeIds) {
      const currentKey = this.getStorageKey(storeId)
      for (const version of versions) {
        const oldKey = this.getVersionedKey(storeId, version)
        if (oldKey !== currentKey && localStorage.getItem(oldKey) !== null) {
          localStorage.removeItem(oldKey)
          removed.push(oldKey)
        }
      }
    }
    return removed
  }

  /**
   * 读取当前存储配置（供调试/诊断页展示）
   */
  getConfig(): { prefix: string; version: string; legacyVersions: string[] } {
    return {
      prefix: this.prefix,
      version: this.version,
      legacyVersions: [...this.legacyVersions]
    }
  }

  /**
   * 存储介质类型
   */
  getStorageType(): string {
    return StorageConfig.STORAGE_TYPE
  }
}
