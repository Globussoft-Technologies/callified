const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

const html = fs.readFileSync(path.join(__dirname, 'trial.html'), 'utf8');
const script = html.split('<script>').at(-1).split('</script>')[0];

function setup({ crm, account }) {
  const values = { first_name: 'Test', last_name: 'User', phone: '+911234567890', email: 'original@example.test' };
  const inputs = Object.fromEntries(Object.entries(values).map(([name, value]) => [name, { value }]));
  const elements = Object.fromEntries(
    ['submitBtn', 'trialStatus', 'trialForm', 'formSuccess', 'successTitle', 'successGeneric', 'successCredentials', 'credUsername', 'credPassword']
      .map(id => [id, { style: {} }]),
  );
  elements.trialForm.elements = inputs;
  const requests = [];
  const ctx = vm.createContext({
    document: { getElementById: id => elements[id] },
    AbortSignal, FormData, TypeError,
    fetch: async (url, { body }) => {
      const isCRM = url === '/trial-crm-submit';
      requests.push({ isCRM, email: isCRM ? body.get('contact-email') : JSON.parse(body).email });
      const result = (isCRM ? crm : account).shift();
      if (result instanceof Error) throw result;
      const ok = result === true;
      return {
        ok, status: ok ? 200 : result || 422,
        json: async () => ({ ok, provisioned: ok, credentials: { username: values.email, password: 'fixture' } }),
      };
    },
  });
  vm.runInContext(script, ctx);
  return { elements, inputs, requests, submit: () => ctx.submitForm({ preventDefault() {} }) };
}

test('a CRM failure can be retried without creating another Callified account', async () => {
  const { elements, requests, submit } = setup({ crm: [false, true], account: [true] });
  await submit();
  assert.notEqual(elements.trialForm.style.display, 'none');
  assert.equal(elements.credPassword.textContent, 'fixture');
  assert.equal(elements.submitBtn.disabled, false);
  await submit();
  assert.equal(elements.trialForm.style.display, 'none');
  assert.equal(requests.filter(r => !r.isCRM).length, 1);
  assert.equal(requests.filter(r => r.isCRM).length, 2);
});

test('a Callified retry uses the same contact details already sent to CRM', async () => {
  const { inputs, requests, submit } = setup({ crm: [true], account: [false, true] });
  await submit();
  assert.equal(inputs.email.readOnly, true);
  inputs.email.value = 'changed@example.test';
  await submit();
  assert.equal(requests.length, 3);
  assert.ok(requests.every(r => r.email === 'original@example.test'));
});

test('contact details remain editable if neither service accepted the submission', async () => {
  const { inputs, requests, submit } = setup({ crm: [false, true], account: [false, true] });
  await submit();
  assert.equal(inputs.email.readOnly, false);
  inputs.email.value = 'corrected@example.test';
  await submit();
  assert.deepEqual(requests.map(r => r.email), [
    'original@example.test', 'original@example.test',
    'corrected@example.test', 'corrected@example.test',
  ]);
});

test('a transport error and an upstream error keep the original payload for retries', async () => {
  const { inputs, requests, submit } = setup({
    crm: [new TypeError('Network error'), true],
    account: [503, true],
  });
  await submit();
  assert.equal(inputs.email.readOnly, true);
  inputs.email.value = 'changed@example.test';
  await submit();
  assert.equal(requests.length, 4);
  assert.ok(requests.every(r => r.email === 'original@example.test'));
});
