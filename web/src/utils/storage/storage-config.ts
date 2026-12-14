/**
 * 存储配置统一常量
 *
 * ## 主要功能
 *
 * - 定义所有 localStorage / sessionStorage 使用的固定键名
 * - 集中管理，避免散落在业务代码里的魔法字符串
 * - 与 StorageKeyManager 的版本化键（sys-v{version}-{storeId}）互补：
 *   业务持久化状态走版本化键，少量全局标记走这里的固定键
 *
 * @module utils/storage/storage-config
 */

/**
 * 存储键配置
 */
export const StorageConfig = {
  /** 系统主题（SystemThemeEnum: dark | light | auto） */
  THEME_KEY: 'sys-theme',

  /** 最近一次登录的用户 ID，用于登录页回填 */
  LAST_USER_ID_KEY: 'sys-last-user-id',

  /** 桌面端响应式菜单类型（MenuTypeEnum） */
  RESPONSIVE_MENU_TYPE_KEY: 'sys-responsive-menu-type',

  /** 使用的存储介质 */
  STORAGE_TYPE: 'localStorage'
} as const

export type StorageConfigKey = keyof typeof StorageConfig
