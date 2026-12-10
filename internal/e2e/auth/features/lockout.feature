@lockout
Feature: Attempt limits and recovery

  Scenario: Password attempt limit applies to both account aliases
    Given a verified technical user without a second factor or password expiry
    When the user exhausts the configured password attempt limit using both username and email
    Then a subsequent attempt with the correct password is rate limited
    And no session is issued

  Scenario: Recover authentication after temporary password lockout
    Given a verified technical user with email second factor enabled
    When the user exhausts the configured password attempt limit
    Then correct credentials are rate limited with code "RATE_LIMITED"
    When the actual configured account and IP rate windows have expired
    And the user submits the correct password
    Then an email login challenge is issued without access or refresh credentials
    When the user submits the correct login OTP for that challenge
    Then authentication succeeds

  Scenario: Exhausted second factor challenge cannot be unlocked with the correct code
    Given an active email login challenge for a technical user
    When the user submits incorrect codes until the configured challenge attempt limit is exhausted
    Then the correct OTP for that challenge is rejected
    And no session is issued

  Scenario: Recover using a new second factor challenge
    Given a technical user with an exhausted email login challenge
    When the configured second factor aggregate limits and cooldown permit a new challenge
    And the user submits the correct password
    Then a new email login challenge is issued
    And the exhausted challenge remains unusable
    When the user submits the correct OTP for the new challenge
    Then authentication succeeds

  Scenario: Moderation block is not a temporary password lockout
    Given a verified technical user blocked by moderation
    When the user submits the correct password
    Then authentication is rejected with code "ACCOUNT_BLOCKED"
    When the visitor requests password recovery for the blocked account
    Then the response does not disclose account eligibility
    And the moderation block remains in force
    And no session is issued
