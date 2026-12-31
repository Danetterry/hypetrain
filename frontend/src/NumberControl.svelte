<script>
  import Icon from './Icon.svelte';
  let { name, title, hint, value = $bindable(), min, max, step, disabled } = $props();
  function adjust(direction) {
    const increment = step === 'any' ? 0.1 : step;
    const next = Number(((value ?? min) + direction * increment).toFixed(8));
    value = Math.min(max ?? Infinity, Math.max(min, next));
  }
</script>

<div class="setting">
  <label for="setting-{name}">
    <strong>{title}</strong>
    <span id="h-{name}" class="block text-sm text-mute mt-1">{hint}</span>
  </label>
  <div class="stepper">
    <button
      type="button"
      class="icon-btn"
      aria-label="Уменьшить — {title}"
      disabled={disabled || value <= min}
      onclick={() => adjust(-1)}
    >
      <Icon name="remove" size={18} />
    </button>
    <input
      id="setting-{name}"
      type="number"
      class="num"
      {name}
      bind:value
      {min}
      {max}
      {step}
      {disabled}
      required
      aria-describedby="h-{name}"
    />
    <button
      type="button"
      class="icon-btn"
      aria-label="Увеличить — {title}"
      disabled={disabled || value >= max}
      onclick={() => adjust(1)}
    >
      <Icon name="add" size={18} />
    </button>
  </div>
</div>

<style>
  .setting {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--s4);
    padding: var(--s4) var(--panel-pad);
  }
  :global(.setting) + .setting {
    border-top: 1px solid var(--rule);
  }
  .stepper {
    display: flex;
    align-items: center;
    background: var(--color-base-200);
    border-radius: 9px;
    padding: var(--s1);
    flex: none;
  }
  .stepper:focus-within {
    outline: 2px solid currentColor;
  }
  .stepper button {
    width: 40px;
    height: 40px;
  }
  input {
    appearance: textfield;
    width: 72px;
    text-align: center;
    height: 40px;
    padding: 8px 4px;
    font-size: var(--ui-body);
    line-height: var(--ui-body-line);
    background: var(--color-base-100);
    border-radius: 6px;
    font-weight: bold;
    outline: none;
  }
  input::-webkit-inner-spin-button,
  input::-webkit-outer-spin-button {
    -webkit-appearance: none;
    margin: 0;
  }
  input:user-invalid {
    outline: 2px solid var(--color-error);
  }
  @container (width < 380px) {
    .setting {
      flex-direction: column;
      align-items: stretch;
      gap: var(--s3);
      padding: var(--s4) var(--panel-pad);
    }
    input {
      flex: 1;
    }
    .stepper button {
      width: 44px;
      height: var(--control-size);
    }
    input { height: var(--control-size); padding-block: 10px; }
  }
  @media (hover: none) {
    .stepper button { width: var(--control-size); height: var(--control-size); }
    .stepper input { height: var(--control-size); padding-block: 10px; }
  }
</style>
