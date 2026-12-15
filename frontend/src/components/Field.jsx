// 后台表单统一字段外壳：每个填空都有可见的字段名，不依赖 placeholder
// （placeholder 在填了值 / 编辑态回显时会消失，运营不知道这格是什么参数）。
// 样式复用 styles.css 里「新增可售套餐」已验证过的 field-label/field-hint/field-example 范式。
export function Field({ label, hint, example, required, children, className = '' }) {
  return (
    <label className={`field ${className}`.trim()}>
      <span className="field-label">{label}{required && <em>必填</em>}</span>
      {hint && <span className="field-hint">{hint}</span>}
      {children}
      {example && <span className="field-example">{example}</span>}
    </label>
  )
}

// 只放按钮的字段：靠 justify-content 把按钮对齐到同一行的输入框底部。
export function FieldAction({ children }) {
  return <div className="field field-action">{children}</div>
}
