import { Frame } from 'adg';
import { SingleChoice } from './single-choice';
import { Field, Input } from './field';
import { connectionCopy } from '../fixtures/connection-onboarding';

export default () => [
  <Frame name="onboarding-choice-field" width={632}>
    <div className="w-full bg-surface-raised">
      <div className="flex flex-col gap-3">
        <h3 className="text-small leading-4 font-semibold">{connectionCopy.https}</h3>
        <SingleChoice
          label={connectionCopy.https}
          value={connectionCopy.provider}
          options={connectionCopy.providers.map(label => ({ value: label, label }))}
          fill
        />
      </div>
    </div>
  </Frame>,
  <Frame name="onboarding-field" width={308}>
    <div className="w-full bg-surface-raised">
      <Field label={<span className="flex items-center gap-3">{connectionCopy.domainLabel}</span>}>
        <Input value={connectionCopy.domain} />
      </Field>
    </div>
  </Frame>,
];
