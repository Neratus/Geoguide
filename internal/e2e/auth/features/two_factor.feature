@two_factor
Feature: Second factor authentication

  Scenario: Email second factor completes login
    Given a verified technical user with email second factor enabled
    When the user submits the correct password
    Then an email login challenge is issued without access or refresh credentials
    And an email login OTP is delivered to that user
    When the user submits the correct login OTP for that challenge
    Then authentication succeeds and the authenticated profile is accessible

  Scenario: Incorrect password cannot trigger a second factor challenge
    Given a verified technical user with email second factor enabled
    When the user submits an incorrect password
    Then authentication is rejected with code "INVALID_CREDENTIALS"
    And no login challenge or session is issued
    And no login OTP is queued for that attempt

  Scenario: Incorrect email second factor does not issue a session
    Given an active email login challenge for a technical user
    When the user submits an incorrect login OTP
    Then the second factor is rejected with code "INVALID_SECOND_FACTOR"
    And no session is issued
    When the user submits the correct login OTP for that challenge
    Then authentication succeeds

  Scenario: Login OTP is single use
    Given a technical user authenticated using an email login OTP
    When the user repeats the completed second factor request
    Then the second factor is rejected with code "INVALID_SECOND_FACTOR"
    And no new session is issued

  Scenario: Password recovery OTP cannot satisfy a login challenge
    Given an active email login challenge and a recovery OTP for the same technical user
    When the user submits the recovery challenge ID and its correct OTP to the login second factor endpoint
    Then the second factor is rejected with code "INVALID_SECOND_FACTOR"
    And no session is issued

  Scenario: Expired email login challenge cannot authenticate
    Given an expired email login challenge for a technical user
    When the user submits its correct OTP
    Then the second factor is rejected with code "INVALID_SECOND_FACTOR"
    And no session is issued

  Scenario: Existing TOTP remains a valid second factor
    Given a verified technical user with TOTP enabled
    When the user submits the correct password
    Then a TOTP challenge is issued without access or refresh credentials
    When the user submits a fresh valid TOTP code
    Then authentication succeeds and the authenticated profile is accessible
