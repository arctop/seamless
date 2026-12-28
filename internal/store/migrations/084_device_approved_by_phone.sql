-- The phone that approved a computer's pairing (plan:phone-app): devices.id of
-- a phone, '' for a pairing no phone approved.
--
-- approved_by names the approver credential, and a phone's credential goes
-- with the phone: when the owner revokes it, when an approver reset does, and
-- when the phone unpairs itself, which takes no touch. This column stays, so
-- the owner can still be told which computers a lost phone let in, and revoke
-- them. A relay the phone approved in place carries it too.
ALTER TABLE devices ADD COLUMN approved_by_phone TEXT NOT NULL DEFAULT '';

UPDATE devices SET approved_by_phone = (SELECT c.device_id FROM approver_credentials c WHERE c.id = devices.approved_by AND c.kind = 'phone')
WHERE EXISTS (SELECT 1 FROM approver_credentials c WHERE c.id = devices.approved_by AND c.kind = 'phone');
