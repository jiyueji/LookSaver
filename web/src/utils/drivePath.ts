/** 网盘路径归一：反斜杠当分隔符、去首尾与重复斜杠、丢掉 . 和 ..。
 * 与后端 cleanDrivePath 同一套口径——前端不归一，提交后返回的路径就会跟用户看到的不一样。 */
export function cleanPath(p: string) {
  return (p || '')
    .replace(/\\/g, '/')
    .split('/')
    .map((s) => s.trim())
    .filter((s) => s && s !== '.' && s !== '..')
    .join('/')
}
